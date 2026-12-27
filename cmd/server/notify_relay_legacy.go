package main

// Before #2396 the server kept the push relay state in files next to
// users.db: the enrollment (<users.db>.push-relay.json), the delivery phase
// (.push-relay-lifecycle.json) and the credential of an enrollment in
// progress (.push-relay-pending-<hash>.json, named after the relay). That
// works with one process only. importLegacyRelayState moves them into the
// accounts store once, at startup: only while the store holds no relay state
// (revision 0), then renames each to <name>.imported, so a rollback to
// v3.22 can rename them back. A .imported file matches none of the legacy
// names and is never read. A failed import keeps the files and pauses
// delivery on this server (fail closed); with state in the store the files
// are left alone and ignored.

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/meshcore-analyzer/users"
)

// legacyRelayEnrollment is the format of <users.db>.push-relay.json.
type legacyRelayEnrollment struct {
	PublicOrigin     string   `json:"public_origin"`
	RelayOrigin      string   `json:"relay_origin"`
	AnalyzerID       string   `json:"analyzer_id"`
	SenderCredential string   `json:"sender_credential"`
	Platforms        []string `json:"platforms,omitempty"` // empty in files from before relay presets: iOS and Android
}

// legacyRelayLifecycle is the format of <users.db>.push-relay-lifecycle.json.
type legacyRelayLifecycle struct {
	PublicOrigin string             `json:"public_origin"`
	RelayOrigin  string             `json:"relay_origin"`
	AnalyzerID   string             `json:"analyzer_id"`
	Phase        relayDeliveryPhase `json:"phase"`
}

// legacyRelayPending is the format of <users.db>.push-relay-pending-<hash>.json.
type legacyRelayPending struct {
	PublicOrigin     string `json:"public_origin"`
	SenderCredential string `json:"sender_credential"`
}

func relayEnrollmentPath(dbPath string) string { return dbPath + ".push-relay.json" }

func relayLifecyclePath(dbPath string) string { return dbPath + ".push-relay-lifecycle.json" }

const (
	relayPendingPrefix = ".push-relay-pending-"
	relayPendingSuffix = ".json"
	// legacyImportedSuffix is appended to a legacy file once imported.
	legacyImportedSuffix = ".imported"
)

// relayPendingPath is the pending file of relayOrigin: named after the
// relay, so a credential prepared for one relay was never offered to another.
func relayPendingPath(dbPath, relayOrigin string) string {
	sum := sha256.Sum256([]byte(relayOrigin))
	return dbPath + relayPendingPrefix + hex.EncodeToString(sum[:8]) + relayPendingSuffix
}

// legacyPendingPaths lists the pending files next to dbPath.
func legacyPendingPaths(dbPath string) ([]string, error) {
	dir, base := filepath.Dir(dbPath), filepath.Base(dbPath)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if name := e.Name(); strings.HasPrefix(name, base+relayPendingPrefix) && strings.HasSuffix(name, relayPendingSuffix) {
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out, nil
}

// legacyRelayFilesExist reports whether any legacy file is (or may be) there.
func legacyRelayFilesExist(dbPath string) bool {
	for _, p := range []string{relayEnrollmentPath(dbPath), relayLifecyclePath(dbPath)} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	pending, err := legacyPendingPaths(dbPath)
	return err != nil || len(pending) > 0
}

// readPrivateRelayJSON decodes the private regular file at path into v; a
// missing file reports false. perm, when not zero, is the exact mode the
// file must have; otherwise group and other must have no access.
func readPrivateRelayJSON(path string, perm os.FileMode, v any) (bool, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return true, err
	}
	if !info.Mode().IsRegular() || (perm != 0 && info.Mode().Perm() != perm) || info.Mode().Perm()&0o077 != 0 {
		return true, fmt.Errorf("%s must be a private regular file", filepath.Base(path))
	}
	const maxBytes = 8192
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return true, err
	}
	if len(raw) > maxBytes || json.Unmarshal(raw, v) != nil {
		return true, fmt.Errorf("%s is not a valid push relay file", filepath.Base(path))
	}
	return true, nil
}

// legacyRelayImport is what the legacy files hold, validated.
type legacyRelayImport struct {
	enrollment *users.RelayEnrollment
	phase      relayDeliveryPhase
	hasState   bool // an enrollment or a lifecycle phase to store
	pending    []users.RelayPending
	stateFiles []string // the enrollment and lifecycle files read (renamed after the import)
	unmatched  []string // pending files of a relay this server does not know
	// skipped is the enrollment file when it is not imported (a manual
	// relay is configured, or it was made for another public origin), and
	// skipReason says why. Kept on disk, as the old server ignored it.
	skipped, skipReason string
}

// readLegacyRelayFiles reads and validates the legacy files. manualAnalyzer
// is the analyzerId of a manual pushRelay block in config.json ("" for none),
// also when notifications are off.
func (a *authService) readLegacyRelayFiles(manualAnalyzer string) (legacyRelayImport, bool, error) {
	var out legacyRelayImport
	dbPath := a.set.dbPath
	found := false
	var enrollment legacyRelayEnrollment
	var fileEnrollment *users.RelayEnrollment // read, imported or not
	ok, err := readPrivateRelayJSON(relayEnrollmentPath(dbPath), 0, &enrollment)
	found = found || ok
	if err != nil {
		return out, true, err
	}
	if ok {
		e := users.RelayEnrollment{PublicOrigin: enrollment.PublicOrigin, RelayOrigin: enrollment.RelayOrigin,
			AnalyzerID: enrollment.AnalyzerID, SenderCredential: enrollment.SenderCredential, Platforms: enrollment.Platforms}
		fileEnrollment = &e
		switch {
		// Storing it would make the store prune every other analyzer's
		// push state, the manual relay's included.
		case manualAnalyzer != "" || a.set.notify.relay != nil:
			out.skipped, out.skipReason = relayEnrollmentPath(dbPath), "config.json configures a manual push relay"
		case e.PublicOrigin == "" || e.PublicOrigin != relayPublicOrigin(a.set.baseURL):
			out.skipped, out.skipReason = relayEnrollmentPath(dbPath), "it was made for another public origin"
		default:
			if _, err := a.configuredRelayEnrollment(e); err != nil {
				return out, true, fmt.Errorf("%s: %w", filepath.Base(relayEnrollmentPath(dbPath)), err)
			}
			out.enrollment, out.hasState = &e, true
			out.stateFiles = append(out.stateFiles, relayEnrollmentPath(dbPath))
		}
	}

	var lifecycle legacyRelayLifecycle
	ok, err = readPrivateRelayJSON(relayLifecyclePath(dbPath), 0, &lifecycle)
	found = found || ok
	if err != nil {
		return out, true, err
	}
	if ok {
		if lifecycle.Phase < relayDeliveryPaused || lifecycle.Phase > relayDeliveryRevoked ||
			lifecycle.PublicOrigin == "" || lifecycle.RelayOrigin == "" || lifecycle.AnalyzerID == "" {
			return out, true, fmt.Errorf("%s is not a valid push relay file", filepath.Base(relayLifecyclePath(dbPath)))
		}
		// The phase belonged to one relay: the manual one in config.json,
		// or the enrollment file's. A marker left by another is void.
		if lifecycle == a.legacyLifecycleFor(out.enrollment, lifecycle.Phase) {
			out.phase, out.hasState = lifecycle.Phase, true
		}
		out.stateFiles = append(out.stateFiles, relayLifecyclePath(dbPath))
	}

	paths, err := legacyPendingPaths(dbPath)
	if err != nil {
		return out, true, err
	}
	found = found || len(paths) > 0
	origins := a.knownRelayOrigins(fileEnrollment)
	for _, path := range paths {
		origin, known := origins[path]
		if !known {
			out.unmatched = append(out.unmatched, path)
			continue
		}
		var p legacyRelayPending
		if _, err := readPrivateRelayJSON(path, 0o600, &p); err != nil {
			return out, true, err
		}
		if secret, err := base64.RawURLEncoding.Strict().DecodeString(p.SenderCredential); err != nil || len(secret) != 32 || p.PublicOrigin == "" {
			return out, true, fmt.Errorf("%s is not a valid push relay file", filepath.Base(path))
		}
		out.pending = append(out.pending, users.RelayPending{RelayOrigin: origin, PublicOrigin: p.PublicOrigin,
			SenderCredential: p.SenderCredential, CreatedAt: a.now()})
	}
	return out, found, nil
}

// legacyLifecycleFor is the lifecycle record the old server wrote for the
// relay in use (the manual one, else enrollment) at phase.
func (a *authService) legacyLifecycleFor(enrollment *users.RelayEnrollment, phase relayDeliveryPhase) legacyRelayLifecycle {
	publicOrigin := relayPublicOrigin(a.set.baseURL)
	if publicOrigin == "" {
		publicOrigin = strings.ToLower(a.set.baseURL.Scheme + "://" + a.set.baseURL.Host)
	}
	rec := legacyRelayLifecycle{PublicOrigin: publicOrigin, Phase: phase}
	switch {
	case a.set.notify.relay != nil:
		rec.RelayOrigin, rec.AnalyzerID = a.set.notify.relayOrigin, a.set.notify.relayAnalyzerID
	case enrollment != nil && enrollment.PublicOrigin == relayPublicOrigin(a.set.baseURL):
		rec.RelayOrigin, rec.AnalyzerID = enrollment.RelayOrigin, enrollment.AnalyzerID
	}
	return rec
}

// knownRelayOrigins maps the pending file path of every relay this server
// could have enrolled with (presets, the locked origin, the enrollment's)
// to that relay's origin. A pending file names only a hash of its relay.
func (a *authService) knownRelayOrigins(enrollment *users.RelayEnrollment) map[string]string {
	out := map[string]string{}
	add := func(origin string) {
		if origin != "" {
			out[relayPendingPath(a.set.dbPath, origin)] = origin
		}
	}
	for _, p := range relayPresets {
		add(p.Origin)
	}
	add(a.set.selfEnrollOrigin)
	if enrollment != nil {
		add(enrollment.RelayOrigin)
	}
	return out
}

// existingLegacyFiles lists the legacy files next to dbPath.
func existingLegacyFiles(dbPath string) []string {
	var out []string
	for _, p := range []string{relayEnrollmentPath(dbPath), relayLifecyclePath(dbPath)} {
		if _, err := os.Lstat(p); err == nil {
			out = append(out, p)
		}
	}
	pending, _ := legacyPendingPaths(dbPath)
	return append(out, pending...)
}

// warnLegacyLeftover logs, on every start, a legacy file that stays on
// disk without being imported.
func warnLegacyLeftover(path, why string) {
	holds := "it holds a push relay credential"
	if strings.HasSuffix(path, ".push-relay-lifecycle.json") {
		holds = "it holds no credential"
	}
	log.Printf("[notify] legacy push relay file %s was not imported (%s); %s and can be deleted", path, why, holds)
}

// importLegacyRelayState imports the legacy files (see the file comment).
// Called at startup holding the push relay change lock.
func (a *authService) importLegacyRelayState(notifications *NotificationsConfig) {
	manual := ""
	if notifications != nil && notifications.PushRelay != nil {
		manual = notifications.PushRelay.AnalyzerID
	}
	files, found, readErr := a.readLegacyRelayFiles(manual)
	if !found && readErr == nil {
		return
	}
	where := absForLog(a.set.dbPath) + ".push-relay*.json"
	failed := func(err error) {
		log.Printf("[notify] import push relay state from %s: %v; files kept, push delivery paused on this server", where, err)
		a.relayDelivery.hold.Store(true)
	}
	ignored := func(why string) {
		for _, path := range existingLegacyFiles(a.set.dbPath) {
			warnLegacyLeftover(path, why)
		}
	}
	cur, err := a.st.RelayState()
	if err != nil {
		failed(err)
		return
	}
	if cur.Revision != 0 {
		ignored("the accounts database already holds the push relay state")
		return
	}
	if readErr != nil {
		failed(readErr)
		return
	}
	for _, path := range files.unmatched {
		warnLegacyLeftover(path, "it belongs to a push relay this server is not configured for")
	}
	if files.skipped != "" {
		warnLegacyLeftover(files.skipped, files.skipReason)
	}
	// Pending credentials first: without the state written, a failure
	// leaves revision 0 and the next start imports again.
	var imported []string
	for _, p := range files.pending {
		have, ok, err := a.st.RelayPendingFor(p.RelayOrigin)
		if err != nil {
			failed(err)
			return
		}
		if ok && have.SenderCredential != p.SenderCredential {
			warnLegacyLeftover(relayPendingPath(a.set.dbPath, p.RelayOrigin), "the accounts database holds another pending credential for "+p.RelayOrigin)
			continue
		}
		if !ok {
			if err := a.st.PutRelayPending(p); err != nil {
				failed(err)
				return
			}
		}
		imported = append(imported, relayPendingPath(a.set.dbPath, p.RelayOrigin))
	}
	if files.hasState {
		// files.enrollment is nil with a manual relay or another public
		// origin: from revision 0 that writes no analyzer, so the store
		// prunes nothing.
		if _, err := a.st.SetRelayState(0, users.RelayState{Enrollment: files.enrollment, Phase: files.phase}, a.now()); err != nil {
			if errors.Is(err, users.ErrRelayStateChanged) {
				ignored("another server stored the push relay state meanwhile")
				return
			}
			failed(err)
			return
		}
	}
	imported = append(imported, files.stateFiles...)
	if len(imported) == 0 {
		return
	}
	renamed := 0
	for _, path := range imported {
		// Same directory, so the mode (0600) and owner stay. An earlier
		// .imported file of that name is replaced.
		if err := os.Rename(path, path+legacyImportedSuffix); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				// Imported: with state in the store the file is ignored from now on.
				log.Printf("[notify] rename imported push relay file: %v", err)
			}
			continue
		}
		renamed++
		log.Printf("[notify] imported push relay file %s renamed to %s", path, filepath.Base(path)+legacyImportedSuffix)
	}
	log.Printf("[notify] imported the push relay state from %s into the accounts database (%d file(s)) and renamed %d of them to *%s: they are no longer read; to roll back to v3.22, rename them back, otherwise they can be deleted (the enrollment and pending files hold a push relay credential)",
		where, len(imported), renamed, legacyImportedSuffix)
}
