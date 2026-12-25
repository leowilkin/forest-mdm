package agentd

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// logFile is a log that cannot grow without bound: when the file reaches
// maxSize it is renamed to "<name>.1" (replacing the previous one) and a new
// file is started, so the log uses at most twice maxSize. If the old file
// cannot be moved aside it is emptied instead, and a single record longer
// than maxSize is cut, so the bound holds whatever happens.
type logFile struct {
	mu      sync.Mutex
	path    string
	maxSize int64
	f       *os.File
	size    int64
}

const defaultLogSize = 5 << 20

func openLogFile(path string, maxSize int64) (*logFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	l := &logFile{path: path, maxSize: maxSize}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *logFile) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	whole := len(p)
	if int64(len(p)) > l.maxSize {
		p = p[:l.maxSize]
	}
	if l.size+int64(len(p)) > l.maxSize && l.size > 0 {
		l.f.Close()
		l.f = nil
		_ = os.Remove(l.path + ".1")
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			_ = os.Truncate(l.path, 0) // losing old lines is better than filling the disk
		}
		if err := l.open(); err != nil {
			return 0, err
		}
		if l.size+int64(len(p)) > l.maxSize {
			return 0, errors.New("the log file is full and could not be emptied")
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	if err != nil {
		return n, err
	}
	return whole, nil
}

func (l *logFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
