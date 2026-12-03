-- Graceful harness switch: a handoff_note run carries the planned switch,
-- which the board queues when the note run finishes (spec 0002 §6.7).
ALTER TABLE runs ADD COLUMN switch_to TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN switch_message TEXT NOT NULL DEFAULT '';
