package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var yanbanEmbeddedVersion = "0.0.0-preview"

type updateChildReady struct {
	Attempt string `json:"attempt"`
	Version string `json:"version"`
	Ready   bool   `json:"ready"`
}

var updateReadyOnce sync.Once

func reportUpdateReady() {
	id := os.Getenv("YANBAN_UPDATE_ATTEMPT")
	if !roomHex(id, 16) || !updateVersion.MatchString(yanbanEmbeddedVersion) {
		return
	}
	updateReadyOnce.Do(func() { _ = json.NewEncoder(os.Stdout).Encode(updateChildReady{id, yanbanEmbeddedVersion, true}) })
}

type updateProcessObserver func(*os.Process, <-chan struct{})

func startVerifiedWindowsApp(ctx context.Context, build updateBuild, blob updateBlob, path string, args []string, a updateAttempt, observe updateProcessObserver) (updateReadyProof, *os.Process, error) {
	var proof updateReadyProof
	if !filepath.IsAbs(path) || build.Hash != blob.SHA256 {
		return proof, nil, errors.New("update image was not selected by the staging verifier")
	}
	if e := verifyStagedFile(blob, path); e != nil {
		return proof, nil, e
	}
	deadline, cancel := context.WithDeadline(ctx, a.Deadline)
	defer cancel()
	if deadline.Err() != nil {
		return proof, nil, deadline.Err()
	}
	started := time.Now()
	cmd := exec.Command(path, args...)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, "YANBAN_UPDATE_ATTEMPT") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "YANBAN_UPDATE_ATTEMPT="+a.ID)
	stdout, e := cmd.StdoutPipe()
	if e == nil {
		e = cmd.Start()
	}
	if e != nil {
		return proof, nil, errors.New("candidate did not start")
	}
	result := make(chan updateChildReady, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var ack updateChildReady
		line, e := bufio.NewReaderSize(io.LimitReader(stdout, 2048), 2048).ReadBytes('\n')
		if e == nil {
			d := json.NewDecoder(bytes.NewReader(line))
			d.DisallowUnknownFields()
			if d.Decode(&ack) != nil || d.Decode(new(any)) != io.EOF {
				ack = updateChildReady{}
			}
		}
		result <- ack
		_, _ = io.Copy(io.Discard, stdout)
		_ = cmd.Wait()
	}()
	if observe != nil {
		observe(cmd.Process, done)
	}
	select {
	case ack := <-result:
		proof = updateReadyProof{Attempt: ack.Attempt, Version: ack.Version, Ready: ack.Ready}
		if ack.Attempt == a.ID && ack.Version == build.Version && ack.Ready && verifiedWindowsUpdateImage(uint32(cmd.Process.Pid), path, blob, started) == nil {
			proof.Running = true
			proof.ImageHash = blob.SHA256
		}
	case <-deadline.Done():
	}
	if deadline.Err() != nil {
		proof = updateReadyProof{}
	}
	if !proof.Running {
		_ = cmd.Process.Kill()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
	return proof, cmd.Process, nil
}
func tryWindowsUpdateCandidate(ctx context.Context, j *updateJournal, b updateBuild, blob updateBlob, path string, args []string) (updateBuild, bool, error) {
	return launchWindowsUpdateCandidate(ctx, j, b, blob, path, args, nil)
}
func launchWindowsUpdateCandidate(ctx context.Context, j *updateJournal, b updateBuild, blob updateBlob, path string, args []string, observe updateProcessObserver) (updateBuild, bool, error) {
	a, e := j.start(b, time.Now())
	if e != nil {
		return updateBuild{}, false, e
	}
	proof, child, startErr := startVerifiedWindowsApp(ctx, b, blob, path, args, a, observe)
	current, ok, e := j.finish(a.ID, proof, time.Now())
	if !ok && child != nil {
		_ = child.Kill()
	}
	if e != nil {
		return current, false, e
	}
	return current, ok, startErr
}

type windowsUpdateImage struct {
	Build updateBuild
	Blob  updateBlob
	Path  string
	Args  []string
}

// Invoked by a launcher only after the old application has drained active
// work. Use a known, verified previous executable; no input from the webview
// supplies an executable path or command. Journal failure never commits new.
func activateWindowsWithRollback(ctx context.Context, j *updateJournal, old, next windowsUpdateImage, observeOld, observeNew updateProcessObserver) (updateBuild, bool, error) {
	j.mu.Lock()
	state, e := j.load()
	j.mu.Unlock()
	if e != nil || state.Current != old.Build || old.Build.Hash != old.Blob.SHA256 {
		return updateBuild{}, false, errors.New("known previous build not available")
	}
	if e = verifyStagedFile(old.Blob, old.Path); e != nil {
		return state.Current, false, e
	}
	selected, ok, e := launchWindowsUpdateCandidate(ctx, j, next.Build, next.Blob, next.Path, next.Args, observeNew)
	if ok {
		return selected, true, e
	}
	if selected != old.Build {
		return selected, false, errors.New("cannot confirm previous selection after failed update")
	}
	attempt := updateAttempt{old.Build, hex.EncodeToString(roomRandom(16)), time.Now().Add(25 * time.Second)}
	proof, _, startErr := startVerifiedWindowsApp(context.WithoutCancel(ctx), old.Build, old.Blob, old.Path, old.Args, attempt, observeOld)
	if startErr != nil || !proof.Running {
		return selected, false, errors.New("previous version did not become ready")
	}
	return selected, false, nil
}
