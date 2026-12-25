-- Portable SQL: runs unchanged on SQLite and PostgreSQL.
-- Rules: ids are TEXT, timestamps are BIGINT unix milliseconds, JSON is TEXT,
-- binary is BLOB (rewritten to BYTEA on PostgreSQL), no dialect functions.

CREATE TABLE users (
  id            TEXT PRIMARY KEY,
  email         TEXT NOT NULL UNIQUE,
  name          TEXT NOT NULL DEFAULT '',
  role          TEXT NOT NULL,
  disabled      BOOLEAN NOT NULL DEFAULT FALSE,
  password_hash TEXT NOT NULL,
  created_at    BIGINT NOT NULL,
  last_login_at BIGINT
);

CREATE TABLE sessions (
  token_hash TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at BIGINT NOT NULL,
  expires_at BIGINT NOT NULL
);

CREATE TABLE api_tokens (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL,
  role         TEXT NOT NULL,
  prefix       TEXT NOT NULL,
  token_hash   TEXT NOT NULL UNIQUE,
  created_by   TEXT NOT NULL DEFAULT '',
  created_at   BIGINT NOT NULL,
  last_used_at BIGINT,
  expires_at   BIGINT
);

-- Instance settings. Secret values are encrypted with the instance key.
CREATE TABLE settings (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,
  secret     BOOLEAN NOT NULL DEFAULT FALSE,
  updated_at BIGINT NOT NULL
);

-- Generic key/value storage for channels (protocol state, certificates, queues).
CREATE TABLE kv (
  bucket TEXT NOT NULL,
  key    TEXT NOT NULL,
  value  BLOB NOT NULL,
  PRIMARY KEY (bucket, key)
);

CREATE TABLE devices (
  id            TEXT PRIMARY KEY,
  platform      TEXT NOT NULL,
  name          TEXT NOT NULL DEFAULT '',
  serial        TEXT NOT NULL DEFAULT '',
  hardware_uuid TEXT NOT NULL DEFAULT '',
  model         TEXT NOT NULL DEFAULT '',
  manufacturer  TEXT NOT NULL DEFAULT '',
  os_version    TEXT NOT NULL DEFAULT '',
  status        TEXT NOT NULL,
  assigned_user TEXT NOT NULL DEFAULT '',
  notes         TEXT NOT NULL DEFAULT '',
  facts         TEXT NOT NULL DEFAULT '{}',
  compliant     BOOLEAN,
  enrolled_at   BIGINT,
  last_seen_at  BIGINT,
  created_at    BIGINT NOT NULL,
  updated_at    BIGINT NOT NULL
);
CREATE INDEX devices_serial ON devices(serial);
CREATE INDEX devices_hardware_uuid ON devices(hardware_uuid);
CREATE INDEX devices_platform ON devices(platform);

CREATE TABLE device_channels (
  channel      TEXT NOT NULL,
  external_id  TEXT NOT NULL,
  device_id    TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  state        TEXT NOT NULL DEFAULT '{}',
  enrolled_at  BIGINT NOT NULL,
  last_seen_at BIGINT,
  PRIMARY KEY (channel, external_id)
);
CREATE INDEX device_channels_device ON device_channels(device_id);

CREATE TABLE device_software (
  device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  name      TEXT NOT NULL,
  version   TEXT NOT NULL DEFAULT '',
  source    TEXT NOT NULL DEFAULT '',
  bundle_id TEXT NOT NULL DEFAULT '',
  vendor    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX device_software_device ON device_software(device_id);
CREATE INDEX device_software_name ON device_software(name);

CREATE TABLE device_groups (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL UNIQUE,
  description TEXT NOT NULL DEFAULT '',
  dynamic     BOOLEAN NOT NULL DEFAULT FALSE,
  rule        TEXT NOT NULL DEFAULT '',
  builtin     BOOLEAN NOT NULL DEFAULT FALSE,
  created_at  BIGINT NOT NULL
);

CREATE TABLE group_members (
  group_id  TEXT NOT NULL REFERENCES device_groups(id) ON DELETE CASCADE,
  device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  PRIMARY KEY (group_id, device_id)
);
CREATE INDEX group_members_device ON group_members(device_id);

CREATE TABLE policies (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL UNIQUE,
  description TEXT NOT NULL DEFAULT '',
  enabled     BOOLEAN NOT NULL DEFAULT TRUE,
  priority    BIGINT NOT NULL DEFAULT 0,
  version     BIGINT NOT NULL DEFAULT 1,
  spec        TEXT NOT NULL,
  created_at  BIGINT NOT NULL,
  updated_at  BIGINT NOT NULL
);

CREATE TABLE policy_groups (
  policy_id TEXT NOT NULL REFERENCES policies(id) ON DELETE CASCADE,
  group_id  TEXT NOT NULL REFERENCES device_groups(id) ON DELETE CASCADE,
  PRIMARY KEY (policy_id, group_id)
);

CREATE TABLE policy_status (
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  policy_id  TEXT NOT NULL REFERENCES policies(id) ON DELETE CASCADE,
  channel    TEXT NOT NULL,
  version    BIGINT NOT NULL,
  status     TEXT NOT NULL,
  detail     TEXT NOT NULL DEFAULT '',
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (device_id, policy_id, channel)
);

CREATE TABLE commands (
  id         TEXT PRIMARY KEY,
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  channel    TEXT NOT NULL,
  type       TEXT NOT NULL,
  payload    TEXT NOT NULL DEFAULT '',
  status     TEXT NOT NULL,
  result     TEXT NOT NULL DEFAULT '',
  error      TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  expires_at BIGINT
);
CREATE INDEX commands_device ON commands(device_id, created_at);
CREATE INDEX commands_pending ON commands(device_id, channel, status);

CREATE TABLE enrollment_tokens (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  secret     TEXT NOT NULL UNIQUE,
  group_id   TEXT NOT NULL DEFAULT '',
  max_uses   BIGINT NOT NULL DEFAULT 0,
  uses       BIGINT NOT NULL DEFAULT 0,
  revoked    BOOLEAN NOT NULL DEFAULT FALSE,
  expires_at BIGINT,
  created_by TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL
);

CREATE TABLE scripts (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL UNIQUE,
  description TEXT NOT NULL DEFAULT '',
  platforms   TEXT NOT NULL DEFAULT '[]',
  interpreter TEXT NOT NULL DEFAULT '',
  content     TEXT NOT NULL,
  created_at  BIGINT NOT NULL,
  updated_at  BIGINT NOT NULL
);

CREATE TABLE audit_log (
  id          TEXT PRIMARY KEY,
  at          BIGINT NOT NULL,
  actor_type  TEXT NOT NULL,
  actor_id    TEXT NOT NULL DEFAULT '',
  actor_name  TEXT NOT NULL DEFAULT '',
  action      TEXT NOT NULL,
  target_type TEXT NOT NULL DEFAULT '',
  target_id   TEXT NOT NULL DEFAULT '',
  detail      TEXT NOT NULL DEFAULT '',
  ip          TEXT NOT NULL DEFAULT ''
);
CREATE INDEX audit_log_at ON audit_log(at);
