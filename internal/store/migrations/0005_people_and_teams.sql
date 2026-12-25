-- People are the owners of devices (not console users), teams group people.
-- A device points at one person; the person's teams follow from there.

CREATE TABLE people (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  -- Stored lowercase so the unique index ignores case. Empty means no email.
  email       TEXT NOT NULL DEFAULT '',
  -- The person's id in an outside directory, for a later sync. Empty if none.
  external_id TEXT NOT NULL DEFAULT '',
  created_at  BIGINT NOT NULL,
  updated_at  BIGINT NOT NULL
);
CREATE UNIQUE INDEX people_email ON people(email) WHERE email <> '';
CREATE UNIQUE INDEX people_external_id ON people(external_id) WHERE external_id <> '';

CREATE TABLE teams (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL UNIQUE,
  description TEXT NOT NULL DEFAULT '',
  created_at  BIGINT NOT NULL
);

CREATE TABLE team_members (
  team_id   TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
  person_id TEXT NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  PRIMARY KEY (team_id, person_id)
);
CREATE INDEX team_members_person ON team_members(person_id);

-- NULL rather than '' so SQLite accepts the foreign key on an added column.
ALTER TABLE devices ADD COLUMN person_id TEXT REFERENCES people(id) ON DELETE SET NULL;
CREATE INDEX devices_person ON devices(person_id);
