-- The app library: apps uploaded to Forest, their versions, and where each
-- device stands with each app. Files are kept in the database in chunks so
-- every replica can serve them without a shared volume.

CREATE TABLE blobs (
  id         TEXT PRIMARY KEY,
  size       BIGINT NOT NULL DEFAULT 0,
  sha256     TEXT NOT NULL DEFAULT '',
  complete   BOOLEAN NOT NULL DEFAULT FALSE,
  created_at BIGINT NOT NULL
);

CREATE TABLE blob_chunks (
  blob_id TEXT NOT NULL REFERENCES blobs(id) ON DELETE CASCADE,
  seq     INTEGER NOT NULL,
  data    BLOB NOT NULL,
  PRIMARY KEY (blob_id, seq)
);

CREATE TABLE apps (
  id         TEXT PRIMARY KEY,
  kind       TEXT NOT NULL,
  identifier TEXT NOT NULL,
  name       TEXT NOT NULL,
  platforms  TEXT NOT NULL DEFAULT '[]',
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX apps_kind_identifier ON apps(kind, identifier);

CREATE TABLE app_versions (
  id         TEXT PRIMARY KEY,
  app_id     TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  version    TEXT NOT NULL DEFAULT '',
  build      TEXT NOT NULL DEFAULT '',
  min_os     TEXT NOT NULL DEFAULT '',
  file_name  TEXT NOT NULL,
  size       BIGINT NOT NULL,
  sha256     TEXT NOT NULL,
  blob_id    TEXT NOT NULL REFERENCES blobs(id),
  signing    TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX app_versions_build ON app_versions(app_id, version, build);
CREATE INDEX app_versions_app ON app_versions(app_id, created_at);

CREATE TABLE app_installs (
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  app_id     TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  version_id TEXT NOT NULL,
  status     TEXT NOT NULL,
  detail     TEXT NOT NULL DEFAULT '',
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (device_id, app_id)
);
CREATE INDEX app_installs_app ON app_installs(app_id);
