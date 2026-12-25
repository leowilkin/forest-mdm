-- An enrollment link can be made for one existing device: the device that
-- enrolls with it is attached to that record as another channel.
ALTER TABLE enrollment_tokens ADD COLUMN device_id TEXT NOT NULL DEFAULT '';

-- A device has at most one link per channel.
CREATE UNIQUE INDEX device_channels_one_per_channel ON device_channels(device_id, channel);
