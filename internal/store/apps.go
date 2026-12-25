package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	"forestmdm/internal/core"
)

// ---- blobs ----

// BlobChunk is how many bytes one blob_chunks row holds. Large enough that a
// big file is a few hundred rows, small enough that one row is never a
// problem for either database or for memory.
const BlobChunk = 4 << 20

// ErrTooLarge is returned by WriteBlob when the reader holds more than allowed.
var ErrTooLarge = errors.New("file too large")

// WriteBlob stores everything r yields, up to max bytes, and returns the new
// blob's id, size and SHA-256. Each chunk is its own statement, so a large
// upload never holds a long transaction. The blob is only marked complete
// once every chunk is in; Maintain removes blobs that never complete and
// blobs nothing refers to.
func (s *Store) WriteBlob(ctx context.Context, id string, r io.Reader, max int64) (size int64, sum string, err error) {
	if _, err := s.Exec(ctx, `INSERT INTO blobs (id, size, sha256, complete, created_at) VALUES (?, 0, '', FALSE, ?)`, id, nowMillis()); err != nil {
		return 0, "", err
	}
	defer func() {
		if err != nil {
			_ = s.DeleteBlob(context.WithoutCancel(ctx), id)
		}
	}()
	h := sha256.New()
	buf := make([]byte, BlobChunk)
	for seq := 0; ; seq++ {
		n, rerr := io.ReadFull(r, buf)
		if n > 0 {
			if size+int64(n) > max {
				return 0, "", ErrTooLarge
			}
			h.Write(buf[:n])
			if _, err := s.Exec(ctx, `INSERT INTO blob_chunks (blob_id, seq, data) VALUES (?, ?, ?)`, id, seq, buf[:n]); err != nil {
				return 0, "", err
			}
			size += int64(n)
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			return 0, "", rerr
		}
	}
	sum = hex.EncodeToString(h.Sum(nil))
	if _, err := s.Exec(ctx, `UPDATE blobs SET size = ?, sha256 = ?, complete = TRUE WHERE id = ?`, size, sum, id); err != nil {
		return 0, "", err
	}
	return size, sum, nil
}

func (s *Store) DeleteBlob(ctx context.Context, id string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM blob_chunks WHERE blob_id = ?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM blobs WHERE id = ?`, id)
		return err
	})
}

// CleanBlobs removes blobs older than before that never completed or that no
// app version refers to.
func (s *Store) CleanBlobs(ctx context.Context, before core.Time) (int, error) {
	rows, err := s.Query(ctx, `SELECT id FROM blobs WHERE created_at < ? AND (complete = FALSE OR NOT EXISTS (SELECT 1 FROM app_versions v WHERE v.blob_id = blobs.id))`, before)
	ids, err := collect(rows, err, func(sc scanner) (string, error) {
		var id string
		return id, sc.Scan(&id)
	})
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := s.DeleteBlob(ctx, id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// Blob reads a stored blob. It implements io.ReaderAt and io.ReadSeeker, so
// it can back archive/zip and http.ServeContent. It is not safe for
// concurrent use.
type Blob struct {
	s    *Store
	ctx  context.Context
	id   string
	size int64
	pos  int64

	seq int // chunk held in buf, -1 for none
	buf []byte
}

// OpenBlob returns a reader for a complete blob.
func (s *Store) OpenBlob(ctx context.Context, id string) (*Blob, error) {
	var size int64
	var complete bool
	if err := s.QueryRow(ctx, `SELECT size, complete FROM blobs WHERE id = ?`, id).Scan(&size, &complete); err != nil {
		return nil, notFound(err)
	}
	if !complete {
		return nil, ErrNotFound
	}
	return &Blob{s: s, ctx: ctx, id: id, size: size, seq: -1}, nil
}

func (b *Blob) Size() int64 { return b.size }

func (b *Blob) chunk(seq int) ([]byte, error) {
	if seq == b.seq {
		return b.buf, nil
	}
	var data []byte
	if err := b.s.QueryRow(b.ctx, `SELECT data FROM blob_chunks WHERE blob_id = ? AND seq = ?`, b.id, seq).Scan(&data); err != nil {
		return nil, notFound(err)
	}
	b.seq, b.buf = seq, data
	return data, nil
}

func (b *Blob) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	n := 0
	for n < len(p) {
		if off >= b.size {
			return n, io.EOF
		}
		data, err := b.chunk(int(off / BlobChunk))
		if err != nil {
			return n, err
		}
		within := int(off % BlobChunk)
		if within >= len(data) {
			return n, io.ErrUnexpectedEOF
		}
		c := copy(p[n:], data[within:])
		n += c
		off += int64(c)
	}
	return n, nil
}

func (b *Blob) Read(p []byte) (int, error) {
	if b.pos >= b.size {
		return 0, io.EOF
	}
	if rest := b.size - b.pos; int64(len(p)) > rest {
		p = p[:rest]
	}
	n, err := b.ReadAt(p, b.pos)
	b.pos += int64(n)
	if err == io.EOF && n > 0 {
		err = nil
	}
	return n, err
}

func (b *Blob) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += b.pos
	case io.SeekEnd:
		offset += b.size
	default:
		return 0, errors.New("bad whence")
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	b.pos = offset
	return offset, nil
}

// ---- apps ----

const appCols = `id, kind, identifier, name, platforms, created_at, updated_at`

func scanApp(sc scanner) (*core.App, error) {
	var x core.App
	var platforms string
	if err := sc.Scan(&x.ID, &x.Kind, &x.Identifier, &x.Name, &platforms, &x.CreatedAt, &x.UpdatedAt); err != nil {
		return nil, err
	}
	x.Platforms = []core.Platform{}
	_ = json.Unmarshal([]byte(platforms), &x.Platforms)
	return &x, nil
}

const versionCols = `id, app_id, version, build, min_os, file_name, size, sha256, signing, mac, created_at`

func scanVersion(sc scanner) (*core.AppVersion, error) {
	var v core.AppVersion
	var signing, mac string
	if err := sc.Scan(&v.ID, &v.AppID, &v.Version, &v.Build, &v.MinOS, &v.FileName, &v.Size, &v.SHA256, &signing, &mac, &v.CreatedAt); err != nil {
		return nil, err
	}
	if mac != "" {
		v.Mac = &core.MacContents{}
		if json.Unmarshal([]byte(mac), v.Mac) != nil {
			v.Mac = nil
		}
	}
	if signing != "" {
		v.Signing = &core.AppSigning{}
		if json.Unmarshal([]byte(signing), v.Signing) != nil {
			v.Signing = nil
		}
	}
	v.Label = core.AppVersionLabel(v.Version, v.Build)
	return &v, nil
}

// Apps lists the library with each app's newest version.
func (s *Store) Apps(ctx context.Context) ([]*core.App, error) {
	rows, err := s.Query(ctx, `SELECT `+appCols+` FROM apps ORDER BY LOWER(name), identifier`)
	apps, err := collect(rows, err, scanApp)
	if err != nil {
		return nil, err
	}
	for _, x := range apps {
		if x.Latest, err = s.LatestAppVersion(ctx, x.ID); err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	return apps, nil
}

func (s *Store) App(ctx context.Context, id string) (*core.App, error) {
	x, err := scanApp(s.QueryRow(ctx, `SELECT `+appCols+` FROM apps WHERE id = ?`, id))
	if err != nil {
		return nil, notFound(err)
	}
	if x.Latest, err = s.LatestAppVersion(ctx, x.ID); err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return x, nil
}

func (s *Store) AppByIdentifier(ctx context.Context, kind, identifier string) (*core.App, error) {
	x, err := scanApp(s.QueryRow(ctx, `SELECT `+appCols+` FROM apps WHERE kind = ? AND identifier = ?`, kind, identifier))
	if err != nil {
		return nil, notFound(err)
	}
	return x, nil
}

// SaveApp inserts or updates an app's own fields.
func (s *Store) SaveApp(ctx context.Context, x *core.App) error {
	platforms, _ := json.Marshal(x.Platforms)
	_, err := s.Exec(ctx, `INSERT INTO apps (`+appCols+`) VALUES (`+placeholders(7)+`)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, platforms = excluded.platforms, updated_at = excluded.updated_at`,
		x.ID, x.Kind, x.Identifier, x.Name, string(platforms), x.CreatedAt, x.UpdatedAt)
	return err
}

// DeleteApp removes an app, its versions, its install records and its files.
func (s *Store) DeleteApp(ctx context.Context, id string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		ctx := context.WithValue(ctx, transactionKey{s}, tx)
		rows, err := tx.Query(ctx, `SELECT blob_id FROM app_versions WHERE app_id = ?`, id)
		blobs, err := collect(rows, err, func(sc scanner) (string, error) {
			var b string
			return b, sc.Scan(&b)
		})
		if err != nil {
			return err
		}
		for _, q := range []string{`DELETE FROM app_installs WHERE app_id = ?`, `DELETE FROM app_versions WHERE app_id = ?`, `DELETE FROM apps WHERE id = ?`} {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		for _, b := range blobs {
			if err := s.DeleteBlob(ctx, b); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) AppVersions(ctx context.Context, appID string) ([]core.AppVersion, error) {
	rows, err := s.Query(ctx, `SELECT `+versionCols+` FROM app_versions WHERE app_id = ? ORDER BY created_at DESC, id DESC`, appID)
	list, err := collect(rows, err, scanVersion)
	out := make([]core.AppVersion, 0, len(list))
	for _, v := range list {
		out = append(out, *v)
	}
	return out, err
}

func (s *Store) AppVersion(ctx context.Context, id string) (*core.AppVersion, error) {
	v, err := scanVersion(s.QueryRow(ctx, `SELECT `+versionCols+` FROM app_versions WHERE id = ?`, id))
	return v, notFound(err)
}

func (s *Store) LatestAppVersion(ctx context.Context, appID string) (*core.AppVersion, error) {
	v, err := scanVersion(s.QueryRow(ctx, `SELECT `+versionCols+` FROM app_versions WHERE app_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, appID))
	return v, notFound(err)
}

// AppVersionBlob returns the blob holding a version's file.
func (s *Store) AppVersionBlob(ctx context.Context, versionID string) (string, error) {
	var id string
	err := s.QueryRow(ctx, `SELECT blob_id FROM app_versions WHERE id = ?`, versionID).Scan(&id)
	return id, notFound(err)
}

// InsertAppVersion records an uploaded version whose file is already in blobID.
func (s *Store) InsertAppVersion(ctx context.Context, v *core.AppVersion, blobID string) error {
	signing := ""
	if v.Signing != nil {
		b, _ := json.Marshal(v.Signing)
		signing = string(b)
	}
	mac := ""
	if v.Mac != nil {
		b, _ := json.Marshal(v.Mac)
		mac = string(b)
	}
	_, err := s.Exec(ctx, `INSERT INTO app_versions (id, app_id, version, build, min_os, file_name, size, sha256, blob_id, signing, mac, created_at)
		VALUES (`+placeholders(12)+`)`, v.ID, v.AppID, v.Version, v.Build, v.MinOS, v.FileName, v.Size, v.SHA256, blobID, signing, mac, v.CreatedAt)
	return err
}

// AddAppVersion saves an app (new or changed) and a new version of it in one transaction.
func (s *Store) AddAppVersion(ctx context.Context, x *core.App, v *core.AppVersion, blobID string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		ctx := context.WithValue(ctx, transactionKey{s}, tx)
		if err := s.SaveApp(ctx, x); err != nil {
			return err
		}
		return s.InsertAppVersion(ctx, v, blobID)
	})
}

// DeleteAppVersion removes one version and its file.
func (s *Store) DeleteAppVersion(ctx context.Context, id string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		ctx := context.WithValue(ctx, transactionKey{s}, tx)
		blob, err := s.AppVersionBlob(ctx, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM app_versions WHERE id = ?`, id); err != nil {
			return err
		}
		return s.DeleteBlob(ctx, blob)
	})
}

// ---- installs ----

func (s *Store) SetAppInstall(ctx context.Context, x core.AppInstall) error {
	_, err := s.Exec(ctx, `INSERT INTO app_installs (device_id, app_id, version_id, status, detail, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (device_id, app_id) DO UPDATE SET version_id = excluded.version_id, status = excluded.status, detail = excluded.detail, updated_at = excluded.updated_at`,
		x.DeviceID, x.AppID, x.VersionID, x.Status, x.Detail, x.UpdatedAt)
	return err
}

func (s *Store) DeleteAppInstall(ctx context.Context, deviceID, appID string) error {
	_, err := s.Exec(ctx, `DELETE FROM app_installs WHERE device_id = ? AND app_id = ?`, deviceID, appID)
	return err
}

// AppInstalls lists install records for an app, or for a device, or both.
func (s *Store) AppInstalls(ctx context.Context, appID, deviceID string) ([]core.AppInstall, error) {
	q := `SELECT i.device_id, d.name, i.app_id, i.version_id, i.status, i.detail, i.updated_at FROM app_installs i JOIN devices d ON d.id = i.device_id WHERE 1 = 1`
	var args []any
	if appID != "" {
		q += ` AND i.app_id = ?`
		args = append(args, appID)
	}
	if deviceID != "" {
		q += ` AND i.device_id = ?`
		args = append(args, deviceID)
	}
	rows, err := s.Query(ctx, q+` ORDER BY LOWER(d.name), i.device_id`, args...)
	return collect(rows, err, func(sc scanner) (core.AppInstall, error) {
		var x core.AppInstall
		return x, sc.Scan(&x.DeviceID, &x.DeviceName, &x.AppID, &x.VersionID, &x.Status, &x.Detail, &x.UpdatedAt)
	})
}
