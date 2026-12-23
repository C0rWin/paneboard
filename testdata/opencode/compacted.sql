-- ses_tidy: a turn edits files through patch, edit and write, then the user compacts the
-- session and asks for more. Stages are split on "-- next" lines.
INSERT INTO session_v2 (id, project_id, parent_id, slug, directory, title, version, cost, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write, time_created, time_updated, time_idle, idle_outcome, time_busy) VALUES
 ('ses_tidy', 'prj_2', NULL, 'neat-shelf', '/home/dev/workshop', 'Tidy the workshop', '2.5.1', 0.2, 1200, 300, 100, 800, 0, 1798001000000, 1798001020000, 1798001009500, 'succeeded', 1798001000000);

INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES
 ('msg_t1', 'ses_tidy', 'user', 1, 1798001000000, 1798001000000, '{"time":{"created":1798001000000},"text":"tidy the workshop shelves","files":[],"agents":[]}'),
 ('msg_t2', 'ses_tidy', 'assistant', 2, 1798001000100, 1798001009000, '{"time":{"created":1798001000100,"firstToken":1798001000500,"completed":1798001009000},"agent":"build","model":{"providerID":"openai","id":"gpt-5","variant":"default"},"content":[],"finish":"stop","cost":0.2,"tokens":{"input":1200,"output":300,"reasoning":100,"cache":{"read":800,"write":0}}}'),
 ('msg_t3', 'ses_tidy', 'idle', 3, 1798001009500, 1798001009500, '{"time":{"created":1798001009500},"outcome":"succeeded"}'),
 ('msg_t4', 'ses_tidy', 'compaction', 4, 1798001020000, 1798001020000, '{"time":{"created":1798001020000},"status":"running","reason":"manual","summary":""}');

INSERT INTO session_part (message_id, session_id, ordinal, type, call_id, time_created, time_updated, data) VALUES
 ('msg_t2', 'ses_tidy', 0, 'text', NULL, 1798001001000, 1798001001000, '{"type":"text","text":"Sorting the shelves.","time":{"created":1798001001000}}'),
 ('msg_t2', 'ses_tidy', 1, 'tool', 'call_p', 1798001002000, 1798001003000, '{"type":"tool","id":"call_p","name":"patch","state":{"status":"completed","input":{"patchText":"*** Begin Patch\n*** Update File: shelves/top.txt\n@@\n-rake\n+rake, hoe\n*** Add File: shelves/labels.txt\n+tools\n*** Update File: notes/old.txt\n*** Move to: notes/new.txt\n@@\n-glue\n+tape\n*** End Patch"},"content":[{"type":"text","text":"Success."}]},"time":{"created":1798001002000,"completed":1798001003000}}'),
 ('msg_t2', 'ses_tidy', 2, 'tool', 'call_e', 1798001004000, 1798001004500, '{"type":"tool","id":"call_e","name":"edit","state":{"status":"completed","input":{"path":"shelves/top.txt","oldString":"hoe","newString":"hoe, spade"},"content":[{"type":"text","text":"Edit applied."}]},"time":{"created":1798001004000,"completed":1798001004500}}'),
 ('msg_t2', 'ses_tidy', 3, 'tool', 'call_f', 1798001005000, 1798001005500, '{"type":"tool","id":"call_f","name":"edit","state":{"status":"error","input":{"path":"shelves/bottom.txt","oldString":"saw","newString":"saws"},"error":{"type":"tool.execution","message":"oldString not found"}},"time":{"created":1798001005000,"completed":1798001005500}}'),
 ('msg_t2', 'ses_tidy', 4, 'tool', 'call_w', 1798001006000, 1798001006500, '{"type":"tool","id":"call_w","name":"write","state":{"status":"error","input":{"path":"shelves/floor.txt","content":"swept"},"error":{"type":"aborted","message":"The user rejected permission"}},"time":{"created":1798001006000,"completed":1798001006500}}'),
 ('msg_t2', 'ses_tidy', 5, 'text', NULL, 1798001009000, 1798001009000, '{"type":"text","text":"Shelves sorted.","time":{"created":1798001009000}}');
-- next
UPDATE session_message SET time_updated = 1798001025000,
 data = '{"time":{"created":1798001020000,"completed":1798001025000},"status":"completed","reason":"manual","model":{"providerID":"openai","id":"gpt-5-mini","variant":"default"},"summary":"Shelves tidied; files edited.","cost":0.01,"tokens":{"input":2000,"output":150,"reasoning":0,"cache":{"read":0,"write":0}}}'
 WHERE id = 'msg_t4';
UPDATE session_v2 SET tokens_input = 3200, tokens_output = 450, time_updated = 1798001025000 WHERE id = 'ses_tidy';
-- next
INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES
 ('msg_t5', 'ses_tidy', 'user', 5, 1798001030000, 1798001030000, '{"time":{"created":1798001030000},"text":"now sort the nails","files":[],"agents":[]}'),
 ('msg_t6', 'ses_tidy', 'assistant', 6, 1798001030100, 1798001035000, '{"time":{"created":1798001030100,"completed":1798001035000},"agent":"build","model":{"providerID":"openai","id":"gpt-5","variant":"default"},"content":[],"finish":"stop","cost":0.05,"tokens":{"input":600,"output":40,"reasoning":10,"cache":{"read":300,"write":0}}}'),
 ('msg_t7', 'ses_tidy', 'idle', 7, 1798001036000, 1798001036000, '{"time":{"created":1798001036000},"outcome":"succeeded"}');
INSERT INTO session_part (message_id, session_id, ordinal, type, call_id, time_created, time_updated, data) VALUES
 ('msg_t6', 'ses_tidy', 0, 'tool', 'call_n', 1798001031000, 1798001032000, '{"type":"tool","id":"call_n","name":"edit","state":{"status":"completed","input":{"filePath":"bins/nails.txt","oldString":"mixed","newString":"by size"},"content":[{"type":"text","text":"Edit applied."}]},"time":{"created":1798001031000,"completed":1798001032000}}'),
 ('msg_t6', 'ses_tidy', 1, 'text', NULL, 1798001035000, 1798001035000, '{"type":"text","text":"Nails sorted by size.","time":{"created":1798001035000}}');
UPDATE session_v2 SET tokens_input = 3800, tokens_output = 490, tokens_reasoning = 110, tokens_cache_read = 1100,
 time_busy = 1798001030000, time_idle = 1798001036000, time_updated = 1798001036000 WHERE id = 'ses_tidy';
