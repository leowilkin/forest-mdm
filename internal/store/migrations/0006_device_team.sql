-- A device can belong to a team directly, for shared devices nobody owns
-- (a lab iPad, a front desk computer). Its teams are this one plus the teams
-- of its person, if it has one.
ALTER TABLE devices ADD COLUMN team_id TEXT REFERENCES teams(id) ON DELETE SET NULL;
CREATE INDEX devices_team ON devices(team_id);
