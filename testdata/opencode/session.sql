-- ses_garden: an earlier turn stored the 2.3 way (parts inline in the message), the current
-- one the 2.5 way (parts in session_part); a shell call waits on a permission dialog.
INSERT INTO session_v2 (id, project_id, parent_id, slug, directory, title, version, cost, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write, time_created, time_updated, time_idle, idle_outcome, time_busy) VALUES
 ('ses_garden', 'prj_1', NULL, 'green-fern', '/home/dev/garden', 'Plant tomatoes', '2.5.1', 0.42, 1000, 200, 50, 9000, 1200, 1798000100000, 1798000205000, 1798000150000, 'succeeded', 1798000200000),
 ('ses_helper', 'prj_1', 'ses_garden', 'tiny-moss', '/home/dev/garden', 'Find the hose', '2.5.1', 0, 0, 0, 0, 0, 0, 1798000203000, 1798000209000, NULL, NULL, 1798000203000),
 ('ses_broke', 'prj_1', NULL, 'dry-leaf', '/home/dev/shed', 'Sharpen tools', '2.3.2', 0, 0, 0, 0, 0, 0, 1798000300000, 1798000301000, NULL, NULL, NULL);

INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES
 ('msg_01', 'ses_garden', 'user', 1, 1798000100000, 1798000100000, '{"time":{"created":1798000100000},"text":"plant the tomatoes","files":[],"agents":[]}'),
 ('msg_02', 'ses_garden', 'assistant', 2, 1798000100100, 1798000149000, '{"time":{"created":1798000100100,"completed":1798000149000},"agent":"build","content":[{"type":"reasoning","text":"Beds first."},{"type":"text","text":"Let me read the bed plan."},{"type":"tool","id":"call_1","name":"read","state":{"status":"completed","input":{"path":"beds.md"},"content":[{"type":"text","text":"bed A, bed B"}]},"time":{"created":1798000101000,"completed":1798000101500}},{"type":"tool","id":"call_2","name":"todowrite","state":{"status":"completed","input":{"todos":[{"content":"Water beds","status":"pending"},{"content":"Plant tomatoes","status":"in_progress"}]}},"time":{"created":1798000102000,"completed":1798000102100}},{"type":"tool","id":"call_2b","name":"write","state":{"status":"completed","input":{"filePath":"beds.md","content":"bed A, bed B, bed C"}},"time":{"created":1798000103000,"completed":1798000103100}}],"finish":"stop","model":{"providerID":"anthropic","id":"claude-sonnet-4-5","variant":"default"},"cost":0.1,"tokens":{"input":500,"output":100,"reasoning":0,"cache":{"read":4000,"write":1200}}}'),
 ('msg_03', 'ses_garden', 'idle', 3, 1798000150000, 1798000150000, '{"time":{"created":1798000150000},"outcome":"succeeded"}'),
 ('msg_04', 'ses_garden', 'user', 4, 1798000200000, 1798000200000, '{"time":{"created":1798000200000},"text":"now water the beds","files":[],"agents":[]}'),
 ('msg_05', 'ses_garden', 'assistant', 5, 1798000200100, 1798000204000, '{"time":{"created":1798000200100,"firstToken":1798000200900},"agent":"build","model":{"providerID":"anthropic","id":"claude-sonnet-4-5","variant":"default"},"content":[]}'),
 ('msg_b1', 'ses_broke', 'user', 1, 1798000300000, 1798000300000, '{"time":{"created":1798000300000},"text":"sharpen the shears","files":[]}'),
 ('msg_b2', 'ses_broke', 'assistant', 2, 1798000300100, 1798000300900, '{"time":{"created":1798000300100,"completed":1798000300900},"agent":"build","content":[],"finish":"error","error":{"type":"provider.auth","message":"Invalid API key"}}'),
 ('msg_b3', 'ses_broke', 'idle', 3, 1798000301000, 1798000301000, '{"time":{"created":1798000301000},"outcome":"failed","error":{"type":"provider.auth","message":"Invalid API key"}}');

INSERT INTO session_part (message_id, session_id, ordinal, type, call_id, time_created, time_updated, data) VALUES
 ('msg_05', 'ses_garden', 0, 'reasoning', NULL, 1798000200900, 1798000201000, '{"type":"reasoning","text":"Need the hose.","time":{"created":1798000200900,"completed":1798000201000}}'),
 ('msg_05', 'ses_garden', 1, 'text', NULL, 1798000201000, 1798000201100, '{"type":"text","text":"Watering now."}'),
 ('msg_05', 'ses_garden', 2, 'tool', 'call_3', 1798000201200, 1798000201300, '{"type":"tool","id":"call_3","name":"shell","state":{"status":"error","input":{"command":"hose --on"},"error":{"type":"tool.execution","message":"hose: not found"}},"time":{"created":1798000201200,"completed":1798000201300}}'),
 ('msg_05', 'ses_garden', 3, 'tool', 'call_4', 1798000201400, 1798000201500, '{"type":"tool","id":"call_4","name":"grep","state":{"status":"error","input":{"pattern":"hose"},"error":{"type":"tool.execution","message":"Invalid arguments"}},"time":{"created":1798000201400,"completed":1798000201500}}'),
 ('msg_05', 'ses_garden', 4, 'tool', 'call_5', 1798000201600, 1798000202000, '{"type":"tool","id":"call_5","name":"question","state":{"status":"error","input":{"questions":[{"question":"Which hose?","header":"Hose","options":[]}]},"error":{"type":"aborted","message":"The user dismissed this question"}},"time":{"created":1798000201600,"completed":1798000202000}}'),
 ('msg_05', 'ses_garden', 5, 'tool', 'call_6', 1798000203500, 1798000204000, '{"type":"tool","id":"call_6","name":"shell","state":{"status":"running","input":{"command":"./bin/hose --on\n--gentle","description":"Turn the garden hose on"},"metadata":{}},"time":{"created":1798000203500,"ran":1798000204000}}');

INSERT INTO job (notification_id, id, session_id, child_session_id, kind, title, status, recovery, time_created, time_updated) VALUES
 ('msg_j1', 'sh_1', 'ses_garden', NULL, 'shell', 'sprinkler --watch', 'running', '{"kind":"shell"}', 1798000120000, 1798000120000);
