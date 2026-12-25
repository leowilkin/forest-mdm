-- A device has at most one link per channel. No released version could create
-- two, but if a database has them, keep the most recent link of each pair so
-- the index can be built.
DELETE FROM device_channels WHERE EXISTS (
  SELECT 1 FROM device_channels o
  WHERE o.device_id = device_channels.device_id AND o.channel = device_channels.channel
    AND (o.enrolled_at > device_channels.enrolled_at
      OR (o.enrolled_at = device_channels.enrolled_at AND o.external_id > device_channels.external_id)));

CREATE UNIQUE INDEX device_channels_one_per_channel ON device_channels(device_id, channel);
