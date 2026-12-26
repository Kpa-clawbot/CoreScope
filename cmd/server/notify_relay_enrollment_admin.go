package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/meshcore-analyzer/users"
)

// relayPreset is a push relay an admin can pick by name. Any other HTTPS
// relay that implements the push relay contract can be entered as a custom
// origin; it reaches only the users of the app whose push credentials it
// holds.
type relayPreset struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Origin    string   `json:"origin"`
	Platforms []string `json:"platforms"`
	AppURL    string   `json:"appUrl"`
}

var relayPresets = []relayPreset{
	{ID: "nodescope", Name: "NodeScope", Origin: "https://push.nodescope.app", Platforms: []string{"ios", "android"}, AppURL: "https://nodescope.app"},
}

// defaultRelayPlatforms applies to a custom relay unless the server
// configuration names its platforms.
var defaultRelayPlatforms = []string{"ios", "android"}

func relayPresetFor(origin string) (relayPreset, bool) {
	for _, preset := range relayPresets {
		if preset.Origin == origin {
			return preset, true
		}
	}
	return relayPreset{}, false
}

// canonicalRelayOrigin returns the origin in the one form the push relay
// contract defines (spec, Enrollment step 3), so presets and saved
// enrollments compare equal and the enrollment proof signs what the relay
// rebuilds: "https://", a DNS hostname in lowercase ASCII without a trailing
// dot (an internationalized name in its xn-- form; IP literals are not
// accepted), and ":<port>" in plain decimal only when it isn't 443.
func canonicalRelayOrigin(raw string) (string, error) {
	client, err := newNotifyRelayClient(strings.TrimSuffix(strings.TrimSpace(raw), "/"), nil)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(client.origin)
	if err != nil {
		return "", err
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", errors.New("notification relay requires an HTTPS origin")
	}
	if strings.HasSuffix(host, ".") {
		return "", errors.New("notification relay host has more than one trailing dot")
	}
	for i := 0; i < len(host); i++ {
		if host[i] >= utf8.RuneSelf {
			return "", errors.New("notification relay host must be ASCII: write an internationalized domain name in its xn-- form")
		}
	}
	if net.ParseIP(host) != nil || strings.Contains(host, ":") {
		return "", errors.New("notification relay origin must use a DNS hostname, not an IP address")
	}
	port := u.Port()
	if port == "" {
		return "https://" + host, nil
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", errors.New("notification relay origin has an invalid port")
	}
	if n == 443 {
		return "https://" + host, nil
	}
	return "https://" + host + ":" + strconv.Itoa(n), nil
}

// relayProofContext separates enrollment proofs from any other use of the
// key. Spec: docs/specs/2026-11-22-push-relay-contract.md, Enrollment step 3.
const relayProofContext = "corescope-push-relay-proof-v1"

// relayProofMessage is what the analyzer signs for a relay's challenge. It
// names the relay the enrollment was sent to, so a relay cannot pass a proof
// it obtained on to another relay.
func relayProofMessage(relayOrigin string, challenge []byte) []byte {
	return append([]byte(relayProofContext+"\n"+relayOrigin+"\n"), challenge...)
}

// relayEnrollmentFlow is this process's part of the enrollment flow; the
// rest is in the accounts store, so the relay's proof callback reaches any
// replica.
type relayEnrollmentFlow struct {
	// mu serializes push relay changes in this process (lockRelayChange).
	mu        sync.Mutex
	transport http.RoundTripper // Override in tests.
}

// relayProofWindow is how long the enrollment proof answers: the relay
// calls back while it handles the enrollment request, which the relay
// client's timeout bounds; plus a second, as the store keeps whole seconds.
const relayProofWindow = notifyRelayClientTimeout + time.Second

type relayEnrollmentStatus struct {
	State             string        `json:"state"`
	PublicOrigin      string        `json:"publicOrigin"`
	RelayOrigin       string        `json:"relayOrigin,omitempty"`
	RelayName         string        `json:"relayName,omitempty"`
	OriginLocked      bool          `json:"originLocked,omitempty"`
	Presets           []relayPreset `json:"presets,omitempty"`
	AnalyzerID        string        `json:"analyzerId,omitempty"`
	Paused            bool          `json:"paused,omitempty"`
	DisconnectPending bool          `json:"disconnectPending,omitempty"`
	Usage             *pushUsage    `json:"usage,omitempty"`
}

// pushUsage is how this analyzer's users use mobile push: counts only.
// Sent30d and Failed30d count deliveries, one per device, not alerts.
type pushUsage struct {
	Users        int     `json:"users"`
	Devices      int     `json:"devices"`
	ExpiringSoon int     `json:"expiringSoon"`
	Queued       int     `json:"queued"`
	Sent30d      int     `json:"sent30d"`
	Failed30d    int     `json:"failed30d"`
	LastSentAt   *string `json:"lastSentAt,omitempty"`
}

func relayPublicOrigin(base *url.URL) string {
	if base == nil || base.Scheme != "https" || base.User != nil || base.RawQuery != "" || base.Fragment != "" ||
		(base.EscapedPath() != "" && base.EscapedPath() != "/") || (base.Port() != "" && base.Port() != "443") {
		return ""
	}
	host := strings.ToLower(base.Hostname())
	if !strings.Contains(host, ".") || strings.HasSuffix(host, ".") || net.ParseIP(host) != nil {
		return ""
	}
	return "https://" + host
}

func (a *authService) relayEnrollmentStatus() relayEnrollmentStatus {
	status := relayEnrollmentStatus{
		State: "available", RelayOrigin: a.set.selfEnrollOrigin, OriginLocked: a.set.selfEnrollOrigin != "",
		PublicOrigin: relayPublicOrigin(a.set.baseURL),
	}
	settings := a.relaySettings()
	switch {
	case !a.set.notify.enabled:
		status.State = "notifications_disabled"
	case settings.relay != nil:
		status.State = "connected"
		if a.set.notify.relay != nil {
			status.State = "manual"
		}
		status.AnalyzerID, status.RelayOrigin = settings.relayAnalyzerID, settings.relayOrigin
		status.OriginLocked = false
		status.Paused = a.relayDeliveryPaused()
		status.DisconnectPending = a.relayDisconnectPending()
		if sum, err := a.st.PushSummaryFor(settings.relayAnalyzerID, a.now().Add(-30*24*time.Hour), 7*24*time.Hour); err != nil {
			log.Printf("[notify] push admin usage: %v", err)
		} else {
			status.Usage = &pushUsage{Users: sum.Users, Devices: sum.Devices, ExpiringSoon: sum.ExpiringSoon, Queued: sum.Queued,
				Sent30d: sum.Delivered, Failed30d: sum.Failed, LastSentAt: rfc3339Ptr(sum.LastSent)}
		}
	case status.PublicOrigin == "":
		status.State = "unavailable"
	default:
		if !status.OriginLocked {
			status.Presets = relayPresets
		}
	}
	if preset, ok := relayPresetFor(status.RelayOrigin); ok {
		status.RelayName = preset.Name
	}
	return status
}

// selfEnrollRelay picks the relay for an Enable request: the origin locked
// in the server configuration, or the preset or custom origin in the body.
// A non-empty problem is the message for the admin.
func (a *authService) selfEnrollRelay(requested string) (origin string, platforms []string, problem string) {
	if strings.TrimSpace(requested) != "" {
		var err error
		if origin, err = canonicalRelayOrigin(requested); err != nil {
			return "", nil, "Enter the relay as an HTTPS origin, such as https://push.example.org."
		}
	}
	if locked := a.set.selfEnrollOrigin; locked != "" {
		if origin != "" && origin != locked {
			return "", nil, "This server only enrolls with " + locked + "."
		}
		return locked, a.set.selfEnrollPlatforms, ""
	}
	if origin == "" {
		return "", nil, "Choose a relay before enabling push."
	}
	if preset, ok := relayPresetFor(origin); ok {
		return origin, preset.Platforms, ""
	}
	return origin, defaultRelayPlatforms, ""
}

func (s *Server) handlePushRelayEnrollmentStatus(w http.ResponseWriter, _ *http.Request, actor *users.User, _ *users.Session) {
	w.Header().Set("Cache-Control", "no-store")
	if _, err := s.auth.reloadRelayState(); err != nil {
		if st, ok := s.auth.unreadableRelayState(err); ok {
			writeJSON(w, s.auth.unreadableRelayStatus(st))
			return
		}
		log.Printf("[notify] read push relay state for admin #%d: %v", actor.ID, err)
		writeError(w, http.StatusServiceUnavailable, "Could not read the push relay state. Try again.")
		return
	}
	writeJSON(w, s.auth.relayEnrollmentStatus())
}

// handlePushRelayEnrollmentProof answers the relay's challenge while an
// authenticated admin's Enable request is enrolling, on whichever replica
// the relay reaches: the signing seed is in the accounts store for that
// long (users.RelayProofSigner). Passing a relay challenge to this endpoint
// proves control of the public origin to the relay that enrollment was sent
// to, and to no other.
func (s *Server) handlePushRelayEnrollmentProof(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a := s.auth
	// Unauthenticated: the per-IP limit and the query check come before
	// any store access.
	if !a.allow(w, r, a.relayProof) {
		return
	}
	query := r.URL.Query()
	challenges := query["challenge"]
	if len(query) != 1 || len(challenges) != 1 || len(challenges[0]) != base64.RawURLEncoding.EncodedLen(32) {
		writeError(w, http.StatusBadRequest, "invalid enrollment challenge")
		return
	}
	challenge, err := base64.RawURLEncoding.Strict().DecodeString(challenges[0])
	if err != nil || len(challenge) != 32 {
		writeError(w, http.StatusBadRequest, "invalid enrollment challenge")
		return
	}
	signer, ok, err := a.st.RelayProofSigner(a.now())
	if err != nil {
		log.Printf("[notify] read the push relay enrollment proof: %v", err)
		writeError(w, http.StatusServiceUnavailable, "enrollment proof unavailable")
		return
	}
	if !ok || len(signer.ProofSeed) != ed25519.SeedSize {
		writeError(w, http.StatusNotFound, "no enrollment in progress")
		return
	}
	key := ed25519.NewKeyFromSeed(signer.ProofSeed)
	writeJSON(w, struct {
		Signature string `json:"signature"`
	}{base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, relayProofMessage(signer.RelayOrigin, challenge)))})
}

// relayPendingFor returns the pending enrollment with relayOrigin, creating
// it with a new sender credential if there is none. The credential is kept
// across retries, restarts and replicas: the relay returns the original
// enrollment after verifying origin control again.
func (a *authService) relayPendingFor(relayOrigin, publicOrigin string) (users.RelayPending, error) {
	pending, ok, err := a.st.RelayPendingFor(relayOrigin)
	if errors.Is(err, users.ErrRelayCredentialUnreadable) {
		// Sealed with a key this server no longer has: start over too.
		log.Printf("[notify] pending push relay enrollment with %s: %v; replaced with a new credential", relayOrigin, err)
		ok = false
	} else if err != nil {
		return users.RelayPending{}, err
	}
	// A restored users backup keeps the row with its credential blanked:
	// start over with a new one.
	if ok && pending.SenderCredential != "" {
		if pending.PublicOrigin != publicOrigin {
			return users.RelayPending{}, errors.New("pending push relay enrollment belongs to a different public origin")
		}
		secret, err := base64.RawURLEncoding.Strict().DecodeString(pending.SenderCredential)
		if err != nil || len(secret) != 32 {
			return users.RelayPending{}, errors.New("invalid pending relay sender credential")
		}
		return pending, nil
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return users.RelayPending{}, err
	}
	pending = users.RelayPending{RelayOrigin: relayOrigin, PublicOrigin: publicOrigin,
		SenderCredential: base64.RawURLEncoding.EncodeToString(secret[:]), CreatedAt: a.now()}
	if err := a.st.PutRelayPending(pending); err != nil {
		return users.RelayPending{}, err
	}
	return pending, nil
}

// writeRelayLockError answers a failed lockRelayChange.
func writeRelayLockError(w http.ResponseWriter, err error, busy string) {
	if err != nil {
		log.Printf("[notify] push relay change lock: %v", err)
		writeError(w, http.StatusServiceUnavailable, "Could not reach the accounts database. Try again.")
		return
	}
	writeError(w, http.StatusConflict, busy)
}

// relayChangedMessage answers errRelayStateChanged.
const relayChangedMessage = "The push relay settings were changed on another server meanwhile. Reload the page and try again."

func (s *Server) handlePushRelayEnable(w http.ResponseWriter, r *http.Request, actor *users.User, _ *users.Session) {
	w.Header().Set("Cache-Control", "no-store")
	a := s.auth
	release, locked, err := a.lockRelayChange(r.Context())
	if !locked {
		writeRelayLockError(w, err, "push relay enrollment is already running. Try again in a moment.")
		return
	}
	defer release()
	var body struct {
		RelayOrigin string `json:"relayOrigin"`
	}
	if !decodeJSONMax(w, r, &body, 2048, http.StatusRequestEntityTooLarge) {
		return
	}
	if _, err := a.reloadRelayState(); err != nil {
		// Not overwritten: with the key restored the enrollment works again.
		if _, ok := a.unreadableRelayState(err); ok {
			writeError(w, http.StatusConflict, relayUnreadableMessage)
			return
		}
		log.Printf("[notify] read push relay state: %v", err)
		writeError(w, http.StatusServiceUnavailable, "Could not read the push relay state. Try again.")
		return
	}
	status := a.relayEnrollmentStatus()
	switch status.State {
	case "connected", "manual":
		writeJSON(w, status)
		return
	case "notifications_disabled":
		writeError(w, http.StatusConflict, "Enable CoreScope notifications before connecting a push relay.")
		return
	case "unavailable":
		writeError(w, http.StatusConflict, "Set publicBaseUrl to a public HTTPS origin on port 443 before enabling push.")
		return
	}
	relayOrigin, platforms, problem := a.selfEnrollRelay(body.RelayOrigin)
	if problem != "" {
		writeError(w, http.StatusBadRequest, problem)
		return
	}
	pending, err := a.relayPendingFor(relayOrigin, status.PublicOrigin)
	if err != nil {
		writeRelayStoreError(w, "prepare the push relay enrollment credential", err,
			"Could not prepare the server-side enrollment credential. Check the accounts database and public URL.")
		return
	}
	credential := pending.SenderCredential
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not prepare analyzer verification.")
		return
	}
	relay, err := newNotifyRelayClient(relayOrigin, a.relayEnrollment.transport)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not configure the push relay client.")
		return
	}
	// Open the proof route on every replica for this request only.
	proof := pending
	proof.ProofSeed, proof.ProofUntil = privateKey.Seed(), a.now().Add(relayProofWindow)
	if err := a.st.PutRelayPending(proof); err != nil {
		writeRelayStoreError(w, "open the push relay enrollment proof", err, "Could not prepare analyzer verification.")
		return
	}
	req := notifyRelaySelfEnrollmentRequest{
		Origin: status.PublicOrigin, PublicKey: base64.RawURLEncoding.EncodeToString(publicKey), SenderCredential: credential,
	}
	enrollment, err := relay.SelfEnroll(r.Context(), req)
	// The relay has answered: the proof route closes before anything else.
	// Should that write fail, the window still ends at ProofUntil.
	if cerr := a.st.PutRelayPending(pending); cerr != nil {
		log.Printf("[notify] close the push relay enrollment proof: %v; it closes on its own within %s", cerr, relayProofWindow)
	}
	if err != nil {
		writeRelayEnrollmentError(w, err)
		return
	}
	verified, err := relay.Analyzer(r.Context(), credential)
	if err != nil || verified.AnalyzerID != enrollment.AnalyzerID || verified.Origin != status.PublicOrigin {
		writeError(w, http.StatusBadGateway, "Could not verify the relay enrollment. Try Enable again.")
		return
	}
	if err := a.activateRelayEnrollment(relayOrigin, platforms, enrollment.AnalyzerID, credential); err != nil {
		if errors.Is(err, errRelayStateChanged) {
			writeError(w, http.StatusConflict, relayChangedMessage)
			return
		}
		writeRelayStoreError(w, "save the push relay enrollment", err,
			"Could not save the enrollment. Check the accounts database and try Enable again.")
		return
	}
	if err := a.st.DeleteRelayPending(relayOrigin); err != nil {
		// The row holds the active credential, sealed when a key is set.
		// The enrollment is already stored and usable.
		log.Printf("[notify] could not remove the pending push relay enrollment: %v", err)
	}
	a.audit(&actor.ID, "notify.push.enroll", nil, map[string]string{"relayOrigin": relayOrigin})
	writeJSON(w, a.relayEnrollmentStatus())
}

// writeRelayStoreError logs a failed store call and answers msg, or the
// missing encryption key when that is the cause.
func writeRelayStoreError(w http.ResponseWriter, op string, err error, msg string) {
	log.Printf("[notify] %s: %v", op, err)
	if errors.Is(err, users.ErrRelayKeyRequired) {
		msg = "Set userManagement.encryptionKey (or CORESCOPE_ACCOUNTS_KEY) on the server: the accounts database stores the push relay credential only encrypted."
	}
	writeError(w, http.StatusInternalServerError, msg)
}

func (s *Server) handlePushRelayPause(w http.ResponseWriter, r *http.Request, actor *users.User, _ *users.Session) {
	w.Header().Set("Cache-Control", "no-store")
	var request struct {
		Paused *bool `json:"paused"`
	}
	if !decodeJSONMax(w, r, &request, 1024, http.StatusRequestEntityTooLarge) {
		return
	}
	if request.Paused == nil {
		writeError(w, http.StatusBadRequest, "paused must be true or false")
		return
	}

	a := s.auth
	release, locked, err := a.lockRelayChange(r.Context())
	if !locked {
		writeRelayLockError(w, err, "Another push relay change is in progress. Try again in a moment.")
		return
	}
	defer release()
	if _, err := a.reloadRelayState(); err != nil {
		// Not overwritten: with the key restored the enrollment works again.
		if _, ok := a.unreadableRelayState(err); ok {
			writeError(w, http.StatusConflict, relayUnreadableMessage)
			return
		}
		log.Printf("[notify] read push relay state: %v", err)
		writeError(w, http.StatusServiceUnavailable, "Could not read the push relay state. Try again.")
		return
	}
	wasPaused := a.relayDeliveryPaused()
	if err := a.setRelayDeliveryPaused(*request.Paused); err != nil {
		switch {
		case errors.Is(err, errRelayNoEnrollment):
			writeError(w, http.StatusConflict, "Connect a push relay before changing delivery.")
		case errors.Is(err, errRelayDisconnectPending):
			writeError(w, http.StatusConflict, "Finish disconnecting the push relay before changing delivery.")
		case errors.Is(err, errRelayStateChanged):
			writeError(w, http.StatusConflict, relayChangedMessage)
		default:
			log.Printf("[notify] save push delivery setting: %v", err)
			writeError(w, http.StatusInternalServerError, "Could not change push delivery. Try again.")
		}
		return
	}
	if wasPaused != *request.Paused {
		action := "notify.push.resume"
		if *request.Paused {
			action = "notify.push.pause"
		}
		a.audit(&actor.ID, action, nil, nil)
	}
	writeJSON(w, a.relayEnrollmentStatus())
}

func (s *Server) handlePushRelayDisconnect(w http.ResponseWriter, r *http.Request, actor *users.User, _ *users.Session) {
	w.Header().Set("Cache-Control", "no-store")
	a := s.auth
	release, locked, err := a.lockRelayChange(r.Context())
	if !locked {
		writeRelayLockError(w, err, "Another push relay change is in progress. Try again in a moment.")
		return
	}
	defer release()

	if _, err := a.reloadRelayState(); err != nil {
		if st, ok := a.unreadableRelayState(err); ok {
			s.disconnectUnreadableRelay(w, actor, st)
			return
		}
	}
	if err := a.disconnectRelayEnrollment(r.Context()); err != nil {
		switch {
		case errors.Is(err, errRelayNoEnrollment):
			writeJSON(w, a.relayEnrollmentStatus())
		case errors.Is(err, errRelayManualEnrollment):
			writeError(w, http.StatusConflict, "Disconnect this relay using the manual server configuration.")
		case errors.Is(err, errRelayStateChanged):
			writeError(w, http.StatusConflict, relayChangedMessage)
		case errors.Is(err, errRelayRevoke):
			log.Printf("[notify] revoke push relay enrollment: %v", err)
			writeError(w, http.StatusBadGateway, "Could not confirm revocation at the relay. Try Disconnect relay again.")
		default:
			log.Printf("[notify] disconnect push relay enrollment: %v", err)
			writeError(w, http.StatusInternalServerError, "Could not finish disconnecting the push relay. Try Disconnect relay again.")
		}
		return
	}
	a.audit(&actor.ID, "notify.push.disconnect", nil, nil)
	writeJSON(w, a.relayEnrollmentStatus())
}

// disconnectUnreadableRelay answers Disconnect for an enrollment whose
// credential this server cannot read (unreadableRelayState): it is cleared
// here only, whatever the configuration says otherwise.
func (s *Server) disconnectUnreadableRelay(w http.ResponseWriter, actor *users.User, st users.RelayState) {
	a := s.auth
	if err := a.clearUnreadableRelayEnrollment(st); err != nil {
		if errors.Is(err, errRelayStateChanged) {
			writeError(w, http.StatusConflict, relayChangedMessage)
			return
		}
		log.Printf("[notify] disconnect push relay enrollment: %v", err)
		writeError(w, http.StatusInternalServerError, "Could not finish disconnecting the push relay. Try Disconnect relay again.")
		return
	}
	log.Printf("[notify] push relay enrollment %s with %s removed without its credential (not readable with the current encryption key): the relay was not told and still holds the enrollment until it is revoked there",
		st.Enrollment.AnalyzerID, st.Enrollment.RelayOrigin)
	a.audit(&actor.ID, "notify.push.disconnect", nil, map[string]string{
		"relayOrigin": st.Enrollment.RelayOrigin, "relay": "not told: stored credential unreadable"})
	writeJSON(w, a.relayEnrollmentStatus())
}

func writeRelayEnrollmentError(w http.ResponseWriter, err error) {
	var relay *notifyRelayError
	if errors.As(err, &relay) {
		switch relay.Status {
		case http.StatusBadRequest:
			writeError(w, http.StatusBadRequest, "The relay rejected the analyzer's public origin.")
			return
		case http.StatusConflict:
			writeError(w, http.StatusConflict, "This origin already has a relay enrollment. Restore it or revoke it before connecting again.")
			return
		case http.StatusUnprocessableEntity:
			writeError(w, http.StatusUnprocessableEntity, "The relay could not verify this analyzer. Check that its public HTTPS URL exposes the enrollment proof route, and that the relay origin entered here is the relay's own public origin, not an alias (the relay checks the proof against the origin it is configured with).")
			return
		case http.StatusNotFound:
			writeError(w, http.StatusServiceUnavailable, "The push relay is not accepting self-service enrollments.")
			return
		case http.StatusTooManyRequests:
			writeError(w, http.StatusTooManyRequests, "The push relay is busy. Try Enable again in a moment.")
			return
		}
	}
	writeError(w, http.StatusBadGateway, "Could not reach the push relay. Try Enable again.")
}
