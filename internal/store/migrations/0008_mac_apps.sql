-- Mac packages and disk images: what a version installs (its apps under
-- /Applications, its package receipts, what to take from a disk image), as
-- JSON. Empty for iPhone, iPad and Android apps.
ALTER TABLE app_versions ADD COLUMN mac TEXT NOT NULL DEFAULT '';
