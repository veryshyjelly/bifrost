package attachments

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Sweep holds a directory cursor, never an eligibility decision, between jobs.
// Directory changes during a pass may defer entries to the next pass.
type Sweep struct {
	assets *Assets
	dir    *os.File
}

func (a *Assets) NewSweep() *Sweep { return &Sweep{assets: a} }

func (s *Sweep) Close() error {
	if s.dir == nil {
		return nil
	}
	err := s.dir.Close()
	s.dir = nil
	return err
}

const sweepBatch = 128

// Next removes abandoned temporary work and returns candidates for this tick.
func (s *Sweep) Next(ctx context.Context, now time.Time) ([]string, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if s.dir == nil {
		dir, err := os.Open(s.assets.root)
		if err != nil {
			return nil, false, err
		}
		s.dir = dir
	}
	entries, err := s.dir.ReadDir(sweepBatch)
	if err != nil || len(entries) < sweepBatch {
		s.Close()
		if err != nil && err != io.EOF {
			return nil, false, err
		}
	}
	var hashes []string
	for _, entry := range entries {
		if hashPattern.MatchString(entry.Name()) && entry.Type().IsRegular() {
			hashes = append(hashes, entry.Name())
		}
	}
	return hashes, s.dir != nil, s.assets.cleanupTemporary(ctx, now, entries)
}

// Cleanup removes abandoned work without expiring any frozen assets.
func (a *Assets) Cleanup(ctx context.Context, now time.Time) error {
	sweep := a.NewSweep()
	defer sweep.Close()
	for {
		_, more, err := sweep.Next(ctx, now)
		if err != nil || !more {
			return err
		}
	}
}

func (a *Assets) cleanupTemporary(ctx context.Context, now time.Time, entries []os.DirEntry) error {
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !strings.HasPrefix(entry.Name(), ".codec-") && !strings.HasPrefix(entry.Name(), ".incoming-") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.ModTime().Before(now.Add(-24*time.Hour)) || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(a.root, entry.Name())
		if strings.HasPrefix(entry.Name(), ".codec-") && info.IsDir() {
			err = os.RemoveAll(path)
		} else if info.Mode().IsRegular() {
			err = os.Remove(path)
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// ExpireDelivered evicts only proven disposable upload copies. The caller must
// hold runtime ownership and serialize the reference check and unlink with all
// delivery handlers, including ones which haven't committed their plans yet.
func (a *Assets) ExpireDelivered(ctx context.Context, hashes []string) (int, error) {
	root, err := os.OpenRoot(a.root)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	removed := 0
	for _, hash := range hashes {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if !hashPattern.MatchString(hash) {
			continue
		}
		info, err := root.Lstat(hash)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return removed, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := root.Remove(hash); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, err
		}
		removed++
	}
	return removed, nil
}
