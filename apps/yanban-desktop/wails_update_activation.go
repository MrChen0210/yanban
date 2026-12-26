package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The launcher will read this version-selection journal. Nothing here launches
// a process or writes the live installation directory.
type updateBuild struct {
	Version, Hash string
	Revision      uint64
}
type updateAttempt struct {
	Build    updateBuild
	ID       string
	Deadline time.Time
}
type updateJournalState struct {
	Current   updateBuild
	Previous  *updateBuild
	Pending   *updateAttempt
	HighWater uint64
}
type updateJournal struct {
	mu   sync.Mutex
	path string
}

func validUpdateBuild(b updateBuild) bool {
	return b.Revision > 0 && updateVersion.MatchString(b.Version) && validUpdateHash(b.Hash)
}
func validUpdateJournal(x updateJournalState) bool {
	if !validUpdateBuild(x.Current) || x.HighWater < x.Current.Revision {
		return false
	}
	if p := x.Previous; p != nil && (!validUpdateBuild(*p) || p.Revision >= x.Current.Revision) {
		return false
	}
	if p := x.Pending; p != nil {
		return validUpdateBuild(p.Build) && p.Build.Revision == x.HighWater && p.Build.Revision > x.Current.Revision && p.Build.Hash != x.Current.Hash && roomHex(p.ID, 16) && !p.Deadline.IsZero()
	}
	return true
}
func (s *updateJournal) load() (updateJournalState, error) {
	var x updateJournalState
	f, e := os.Open(s.path)
	if e != nil {
		return x, e
	}
	defer f.Close()
	const bound = 8192
	b, e := io.ReadAll(io.LimitReader(f, bound+1))
	if e != nil || len(b) > bound || json.Unmarshal(b, &x) != nil || !validUpdateJournal(x) {
		return updateJournalState{}, errors.New("activation journal unreadable")
	}
	return x, nil
}
func (s *updateJournal) save(x updateJournalState) error {
	if !validUpdateJournal(x) {
		return errors.New("invalid activation state")
	}
	path := filepath.Dir(s.path)
	if e := os.MkdirAll(path, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(path, ".activation-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = json.NewEncoder(f).Encode(x); e == nil {
		e = f.Sync()
	}
	if c := f.Close(); e == nil {
		e = c
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), s.path)
}
func (s *updateJournal) init(verified updateBuild) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, e := os.Lstat(s.path); !errors.Is(e, os.ErrNotExist) {
		return errors.New("activation journal already exists or is unavailable")
	}
	return s.save(updateJournalState{Current: verified, HighWater: verified.Revision})
}

// verified must describe a previously verified, staged build; the current
// version is still selected until the fresh process is checked and ready.
func (s *updateJournal) start(verified updateBuild, now time.Time) (updateAttempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var a updateAttempt
	x, e := s.load()
	if e != nil {
		return a, e
	}
	if x.Pending != nil || !validUpdateBuild(verified) || verified.Revision <= x.HighWater || verified.Hash == x.Current.Hash {
		return a, errors.New("candidate not eligible for activation")
	}
	a = updateAttempt{verified, hex.EncodeToString(roomRandom(16)), now.Add(40 * time.Second)}
	x.Pending = &a
	x.HighWater = verified.Revision
	if e = s.save(x); e != nil {
		return updateAttempt{}, e
	}
	return a, nil
}

type updateReadyProof struct {
	// Image is measured by the launcher from the actual process handle and
	// Version is the embedded version read during the fresh readiness handshake.
	Attempt, ImageHash, Version string
	Running, Ready              bool
}

func (s *updateJournal) finish(attempt string, proof updateReadyProof, now time.Time) (updateBuild, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, e := s.load()
	if e != nil {
		return updateBuild{}, false, e
	}
	a := x.Pending
	if a == nil || a.ID != attempt {
		return x.Current, false, errors.New("stale activation result")
	}
	committed := now.Before(a.Deadline) && proof.Attempt == a.ID && proof.Running && proof.Ready && proof.ImageHash == a.Build.Hash && proof.Version == a.Build.Version
	if committed {
		old := x.Current
		x.Previous = &old
		x.Current = a.Build
	}
	x.Pending = nil
	if e = s.save(x); e != nil {
		return updateBuild{}, false, e
	}
	return x.Current, committed, nil
}

// A launcher restart never adopts an unconfirmed candidate by guessing.
func (s *updateJournal) recover() (updateBuild, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, e := s.load()
	if e != nil {
		return updateBuild{}, e
	}
	if x.Pending != nil {
		x.Pending = nil
		if e = s.save(x); e != nil {
			return updateBuild{}, e
		}
	}
	return x.Current, nil
}
