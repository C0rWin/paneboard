-- The shell call was allowed and the turn ended; the background job finished.
UPDATE session_part SET time_updated = 1798000210000,
 data = '{"type":"tool","id":"call_6","name":"shell","state":{"status":"completed","input":{"command":"./bin/hose --on\n--gentle","description":"Turn the garden hose on"},"content":[{"type":"text","text":"hose on"}]},"time":{"created":1798000203500,"completed":1798000210000}}'
 WHERE message_id = 'msg_05' AND ordinal = 5;
INSERT INTO session_part (message_id, session_id, ordinal, type, call_id, time_created, time_updated, data) VALUES
 ('msg_05', 'ses_garden', 6, 'text', NULL, 1798000210500, 1798000211000, '{"type":"text","text":"The beds are watered.\n\nDONE: tomatoes planted and watered"}');
INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES
 ('msg_06', 'ses_garden', 'idle', 6, 1798000211100, 1798000211100, '{"time":{"created":1798000211100},"outcome":"succeeded"}');
UPDATE session_v2 SET time_idle = 1798000211100, time_updated = 1798000211100, cost = 0.5 WHERE id = 'ses_garden';
DELETE FROM job WHERE id = 'sh_1';
