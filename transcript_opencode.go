package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// opencodeTailer follows one opencode v2 session in its sqlite database. Rows are updated in
// place while a reply streams, so each tick re-reads only rows touched since the newest
// time_updated seen, and only when the database or its WAL changed on disk. Subagents run in
// child sessions; their writes count as events of this one.
type opencodeTailer struct {
	db, id  string
	stamp   string
	since   int64 // ms watermark; rows at exactly this ms are read again
	goalSeq int64
	idleSeq int64
	textKey int64
	callKey int64
	todoKey int64
	ctxSeq  int64 // message that set Context: an assistant reply or a compaction
	modSeq  int64
	compSeq int64
	busy    int64
	idle    int64
	pending map[int64]pendingCall
	settled map[int64]bool // tool calls already counted toward ErrStreak
	s       Session
}

func newOpencodeTailer(path string) *opencodeTailer {
	i := strings.LastIndexByte(path, '#')
	if i < 0 {
		i = len(path)
	}
	return &opencodeTailer{db: path[:i], id: strings.TrimPrefix(path[i:], "#"), goalSeq: -1, idleSeq: -1, textKey: -1, callKey: -1, todoKey: -1,
		ctxSeq: -1, modSeq: -1, compSeq: -1,
		pending: map[int64]pendingCall{}, settled: map[int64]bool{}, s: Session{File: path}}
}

// opencodeRow is one row of opencodeQuery: k is s(ession), m(essage), p(art) or j(ob). The
// token columns hold the session's totals on its row and one reply's usage on a message row.
type opencodeRow struct {
	K      string  `json:"k"`
	Seq    int64   `json:"seq"`
	Ord    int64   `json:"ord"`
	Typ    string  `json:"typ"`
	Txt    string  `json:"txt"`
	Name   string  `json:"name"`
	Status string  `json:"status"`
	Err    string  `json:"err"`
	Intent string  `json:"intent"`
	Todos  string  `json:"todos"`
	T0     int64   `json:"t0"`
	T1     int64   `json:"t1"`
	U      int64   `json:"u"`
	Cost   float64 `json:"cost"`
	Tok    int64   `json:"tok"`
	In     int64   `json:"i"`
	Out    int64   `json:"o"`
	Rsn    int64   `json:"r"`
	CR     int64   `json:"cr"`
	CW     int64   `json:"cw"`
	Files  string  `json:"files"`
}

// opencodePartCols projects a text or tool part held in JSON value {d}. v2.5 keeps parts in
// session_part; earlier v2 builds inline them in the message's content array.
const opencodePartCols = `json_extract({d},'$.type'),
CASE WHEN json_extract({d},'$.type')='text' THEN substr(json_extract({d},'$.text'),1,2000) END,
json_extract({d},'$.name'), json_extract({d},'$.state.status'), json_extract({d},'$.state.error.type'),
substr(coalesce(json_extract({d},'$.state.input.description'), json_extract({d},'$.state.input.command'),
 json_extract({d},'$.state.input.path'), json_extract({d},'$.state.input.filePath'), json_extract({d},'$.state.input.pattern'),
 json_extract({d},'$.state.input.query'), json_extract({d},'$.state.input.url'), json_extract({d},'$.state.input.name'),
 json_extract({d},'$.state.input.prompt')),1,300),
CASE WHEN json_extract({d},'$.name')='todowrite' AND json_extract({d},'$.state.status')='completed' THEN json_extract({d},'$.state.input.todos') END,
json_extract({d},'$.time.created'), 0`

// opencodeFileCol is the path a completed edit tool changed, or the patch naming its files.
const opencodeFileCol = `CASE WHEN json_extract({d},'$.state.status')='completed' THEN CASE
 WHEN json_extract({d},'$.name') IN ('edit','write','multiedit') THEN coalesce(json_extract({d},'$.state.input.path'), json_extract({d},'$.state.input.filePath'))
 WHEN json_extract({d},'$.name') IN ('patch','apply_patch') THEN json_extract({d},'$.state.input.patchText') END END`

var opencodeQuery = strings.NewReplacer(
	"{p}", strings.ReplaceAll(opencodePartCols, "{d}", "p.data"), "{c}", strings.ReplaceAll(opencodePartCols, "{d}", "c.value"),
	"{pf}", strings.ReplaceAll(opencodeFileCol, "{d}", "p.data"), "{cf}", strings.ReplaceAll(opencodeFileCol, "{d}", "c.value"),
).Replace(`
SELECT 's' k, 0 seq, 0 ord, '' typ, '' txt, version name, '' status, '' err, '' intent, NULL todos, time_busy t0, time_idle t1,
 max(time_updated, coalesce((SELECT max(time_updated) FROM session_v2 WHERE parent_id=%[1]s), 0)) u,
 cost, tokens_input+tokens_output+tokens_reasoning tok,
 tokens_input i, tokens_output o, tokens_reasoning r, tokens_cache_read cr, tokens_cache_write cw, NULL files FROM session_v2 WHERE id=%[1]s
UNION ALL
SELECT 'm', seq, 0, type, substr(coalesce(json_extract(data,'$.text'), json_extract(data,'$.error.message')),1,2000),
 coalesce(json_extract(data,'$.model.id'), json_extract(data,'$.modelID')),
 coalesce(json_extract(data,'$.outcome'), json_extract(data,'$.status')), '', '', NULL, time_created, 0, time_updated, 0, 0,
 json_extract(data,'$.tokens.input'), json_extract(data,'$.tokens.output'), json_extract(data,'$.tokens.reasoning'),
 json_extract(data,'$.tokens.cache.read'), json_extract(data,'$.tokens.cache.write'), NULL
 FROM session_message WHERE session_id=%[1]s AND type IN ('user','idle','assistant','compaction') AND time_updated>=%[2]d
UNION ALL
SELECT 'p', m.seq, p.ordinal, {p}, p.time_updated, 0, 0, 0, 0, 0, 0, 0, {pf}
 FROM session_part p JOIN session_message m ON m.id=p.message_id
 WHERE p.session_id=%[1]s AND p.type IN ('text','tool') AND p.time_updated>=%[2]d
UNION ALL
SELECT 'p', m.seq, c.key, {c}, m.time_updated, 0, 0, 0, 0, 0, 0, 0, {cf}
 FROM session_message m, json_each(m.data,'$.content') c
 WHERE m.session_id=%[1]s AND m.type='assistant' AND m.time_updated>=%[2]d AND json_extract(c.value,'$.type') IN ('text','tool')
UNION ALL
SELECT * FROM (SELECT 'j', 0, 0, kind, title, id, status, '', '', NULL, time_created, 0, time_updated, 0, 0, 0, 0, 0, 0, 0, NULL
 FROM job WHERE session_id=%[1]s ORDER BY time_updated DESC LIMIT 20)
UNION ALL
SELECT 'x', 0, 0, 'message/'||type, '', '', '', '', '', NULL, 0, 0, max(time_updated), 0, count(*), 0, 0, 0, 0, 0, NULL
 FROM session_message WHERE session_id=%[1]s AND time_updated>=%[2]d
 AND type NOT IN ('user','idle','assistant','compaction','synthetic','system') GROUP BY type
UNION ALL
SELECT 'x', 0, 0, 'part/'||type, '', '', '', '', '', NULL, 0, 0, max(time_updated), 0, count(*), 0, 0, 0, 0, 0, NULL
 FROM session_part WHERE session_id=%[1]s AND time_updated>=%[2]d AND type NOT IN
 ('text','tool','reasoning','file','patch','subtask','agent','snapshot','retry','compaction','step-start','step-finish')
 GROUP BY type
ORDER BY u, seq, ord`)

// opencodeKey orders parts across a session: message seq, then the part's position in it.
func opencodeKey(seq, ord int64) int64 { return seq<<20 | ord }

func (t *opencodeTailer) update() error {
	stamp := fileStamp(t.db) + fileStamp(t.db+"-wal")
	if stamp == t.stamp {
		return nil
	}
	var rows []opencodeRow
	if err := sqliteJSON(t.db, fmt.Sprintf(opencodeQuery, sqlQuote(t.id), t.since), &rows); err != nil {
		return err
	}
	t.stamp = stamp
	t.s.Jobs = nil
	for i := range rows {
		t.handle(&rows[i])
	}
	return nil
}

func fileStamp(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return "-"
	}
	return fmt.Sprintf("%d.%d;", st.Size(), st.ModTime().UnixNano())
}

func (t *opencodeTailer) handle(r *opencodeRow) {
	if r.U > t.since {
		t.since = r.U
	}
	if at := time.UnixMilli(r.U); r.U > 0 && at.After(t.s.LastEvent) {
		t.s.LastEvent = at
	}
	at := time.UnixMilli(r.T0)
	if r.T0 == 0 {
		at = time.UnixMilli(r.U)
	}
	switch r.K {
	case "s":
		t.s.Cost, t.s.Tokens, t.busy, t.idle = r.Cost, r.Tok, r.T0, r.T1
		t.s.Version = r.Name
		// opencode keeps reasoning apart from output and input apart from the cache.
		t.s.Usage = Usage{Input: r.In, Output: r.Out + r.Rsn, CacheRead: r.CR, CacheWrite: r.CW, Reasoning: r.Rsn}
	case "m":
		t.s.note(r.Typ, true, 1)
		t.message(r, at)
	case "p":
		t.s.note(r.Typ, true, 1)
		t.part(r, at)
	case "x":
		// Rows of types the query does not read, counted in tok.
		t.s.note(r.Typ, false, int(r.Tok))
	case "j":
		// Jobs are re-read whole each query; update() cleared the list.
		t.s.Jobs = append(t.s.Jobs, Job{ID: r.Name, Type: r.Typ, Status: r.Status, Label: r.Txt})
		if at := time.UnixMilli(r.U); at.After(t.s.JobsAt) {
			t.s.JobsAt = at
		}
	}
}

func (t *opencodeTailer) message(r *opencodeRow, at time.Time) {
	switch r.Typ {
	case "user":
		if r.Seq < t.goalSeq {
			return
		}
		if r.Seq > t.goalSeq {
			t.s.ErrStreak = 0
			// The session row comes last in a batch, so its stamps may predate this prompt.
			t.s.TurnEnded = t.idleSeq > t.goalSeq || t.turnEnded()
			t.s.prompt(at)
			t.s.TurnEnded = false
		}
		t.goalSeq = r.Seq
		if goal := strings.TrimSpace(r.Txt); goal != "" {
			t.s.Goal, t.s.GoalAt = goal, at
		}
	case "idle":
		t.idleSeq = max(t.idleSeq, r.Seq)
		// A failed turn (provider or auth error) leaves no reply; its error is the last word.
		if k := opencodeKey(r.Seq, 0); r.Status == "failed" && r.Txt != "" && k >= t.textKey {
			t.textKey, t.s.LastText, t.s.LastTextAt = k, "Error: "+strings.TrimSpace(r.Txt), at
		}
	case "assistant":
		if r.Name != "" && r.Seq >= t.modSeq {
			t.modSeq, t.s.Model = r.Seq, r.Name
		}
		// Usage totals come from the session row; a reply only says how full the window is.
		if ctx := r.In + r.CR + r.CW; ctx > 0 && r.Seq >= t.ctxSeq {
			t.ctxSeq, t.s.Context = r.Seq, ctx
		}
	case "compaction":
		if r.Status == "completed" && r.Seq > t.compSeq {
			t.compSeq = r.Seq
			ctx := t.s.Context
			t.s.compacted(at)
			// A reply after the compaction may have been read first; its figure stands.
			if r.Seq < t.ctxSeq {
				t.s.Context = ctx
			} else {
				t.ctxSeq = r.Seq
			}
		}
	}
}

func (t *opencodeTailer) part(r *opencodeRow, at time.Time) {
	k := opencodeKey(r.Seq, r.Ord)
	if r.Typ == "text" {
		if s := strings.TrimSpace(r.Txt); s != "" && k >= t.textKey {
			t.textKey, t.s.LastText, t.s.LastTextAt = k, s, at
		}
		return
	}
	if k >= t.callKey {
		t.callKey, t.s.Action, t.s.ActionAt = k, r.Name, at
		if intent := strings.TrimSpace(r.Intent); intent != "" {
			first, _, _ := strings.Cut(intent, "\n")
			t.s.Action += " · " + clip(first, 80)
		}
	}
	switch r.Status {
	case "pending", "running":
		t.pending[k] = pendingCall{r.Name, at}
	case "completed", "error":
		delete(t.pending, k)
		if !t.settled[k] {
			t.settled[k] = true
			// "aborted" is the user dismissing a question or interrupting, not a failure.
			if r.Status == "completed" {
				t.s.ErrStreak = 0
				for _, f := range opencodeEdited(r.Name, r.Files) {
					t.s.edited(f)
				}
			} else if r.Err != "aborted" {
				t.s.ErrStreak++
			}
		}
	}
	if r.Todos != "" && k >= t.todoKey {
		var todos []Task
		if json.Unmarshal([]byte(r.Todos), &todos) == nil {
			t.todoKey, t.s.Phases = k, []Phase{{Name: "Todos", Tasks: todos}}
		}
	}
}

// opencodeEdited reads the paths an edit tool changed: its path, or every file a patch names.
func opencodeEdited(tool, s string) []string {
	if s == "" {
		return nil
	}
	if tool != "patch" && tool != "apply_patch" {
		return []string{s}
	}
	var files []string
	for _, l := range strings.Split(s, "\n") {
		for _, p := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
			if f, ok := strings.CutPrefix(l, p); ok {
				files = append(files, strings.TrimSpace(f))
			}
		}
	}
	return files
}

// turnEnded trusts the session's busy/idle stamps and falls back to its idle markers.
func (t *opencodeTailer) turnEnded() bool {
	if t.busy > 0 {
		return t.idle >= t.busy
	}
	return t.idleSeq > t.goalSeq
}

func (t *opencodeTailer) snapshot() *Session {
	s := t.s
	s.TurnEnded = t.turnEnded()
	s.Pending, s.PendingAt = nil, time.Time{}
	if !s.TurnEnded {
		calls := make([]pendingCall, 0, len(t.pending))
		for _, c := range t.pending {
			calls = append(calls, c)
		}
		sort.Slice(calls, func(i, j int) bool { return calls[i].at.Before(calls[j].at) })
		for _, c := range calls {
			s.Pending = append(s.Pending, c.name)
		}
		if len(calls) > 0 {
			s.PendingAt = calls[0].at
		}
	}
	// A job still running from an earlier turn stays news under the current goal.
	for _, j := range s.Jobs {
		if j.Status == "running" && s.JobsAt.Before(s.GoalAt) {
			s.JobsAt = s.GoalAt
		}
	}
	s.Goal = clip(s.Goal, 600)
	s.LastText = clip(s.LastText, replyChars)
	return &s
}
