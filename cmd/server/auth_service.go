package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/meshcore-analyzer/mailer"
	"github.com/meshcore-analyzer/users"
)

// authService is the optional user-management layer. Server.auth is nil
// unless userManagement.enabled, and nothing in this file runs then.
type authService struct {
	st   *users.Store
	mail mailer.Mailer
	set  *userMgmtSettings
	ipr  *wsLimiter // only its clientIP rule is used

	login       *rateLimiter
	signup      *rateLimiter // register, forgot, self-service resend
	hook        *rateLimiter
	settingsPut *rateLimiter // PUT /api/account/settings, per user
	companion   *rateLimiter // companion challenge + link, per IP and per user
	repeater    *rateLimiter // repeater edit, claim and unclaim, per user
	mailTest    *rateLimiter // admin test mail, per admin
	pushover    *rateLimiter // Pushover key checks and test messages, per user
	pushLink    *rateLimiter // push device links, per user
	pushUnlink  *rateLimiter // push device unlinks, per user
	relayProof  *rateLimiter // the unauthenticated enrollment proof route, per client IP (this process)

	// approved is the snapshot of approved hashtag channel names, filled at
	// construction and reloaded from users.db after every proposal decision.
	// approvedMu serialises the reloads so an older read never replaces a
	// newer one.
	approvedMu sync.Mutex
	approved   atomic.Pointer[[]string]

	// notify evaluates node notifications; nil unless
	// userManagement.notifications.enabled.
	notify *notifier
	// relayDelivery caches the push relay state shared through the store
	// (notify_push_lifecycle.go); relayEnrollment is this process's part
	// of the enrollment flow.
	relayDelivery   relayDeliveryState
	relayEnrollment relayEnrollmentFlow

	// obsIdx answers the broker hooks; nil unless observerLogins.enabled
	// (or when its load failed, see newAuthService).
	obsIdx  *observerLoginIndex
	touches authTouches
	// sealbox seals and opens the stored observer passwords; nil when the
	// feature is off or the key is unusable.
	sealbox *users.SecretBox
	now     func() time.Time

	// janitorJob is the janitor's cluster-wide lock (single-instance jobs);
	// only the janitor goroutine touches it.
	janitorJob exclusiveJob
	// tryExclusive is st.TryExclusive; tests replace it to make two
	// replicas' jobs overlap (a lock freed by a dropped connection).
	tryExclusive func(ctx context.Context, name string) (func(), bool, error)

	warnIndistinct sync.Once
	stop           chan struct{}
	stopOnce       sync.Once
	wg             sync.WaitGroup // the janitor, the notifier and the cache reload
	auditWG        sync.WaitGroup // in-flight auditAsync writes
}

func newAuthService(set *userMgmtSettings, st *users.Store, m mailer.Mailer) *authService {
	a := &authService{
		st: st, mail: m, set: set,
		ipr:         &wsLimiter{trustedProxies: set.trustedProxies},
		login:       newRateLimiter(10, 15*time.Minute),
		signup:      newRateLimiter(5, time.Hour),
		hook:        newRateLimiter(600, time.Minute),
		settingsPut: newRateLimiter(60, time.Hour),
		companion:   newRateLimiter(60, time.Hour),
		repeater:    newRateLimiter(120, time.Hour),
		mailTest:    newRateLimiter(3, 10*time.Minute),
		pushover:    newRateLimiter(10, time.Hour),
		pushLink:    newRateLimiter(10, time.Minute),
		pushUnlink:  newRateLimiter(10, time.Minute),
		relayProof:  newRateLimiter(30, time.Minute),
		stop:        make(chan struct{}),
		now:         time.Now,
		janitorJob:  exclusiveJob{name: janitorJobName},
	}
	a.tryExclusive = st.TryExclusive
	if st.IsPostgres() {
		// Several replicas may share the store: count the hits there.
		a.login.share(st, "login")
		a.signup.share(st, "signup")
		a.hook.share(st, "hook")
		a.settingsPut.share(st, "settings")
		a.companion.share(st, "companion")
		a.pushLink.share(st, "push-link")
		a.pushUnlink.share(st, "push-unlink")
	}
	a.refreshApproved()
	if set.observerLogins.enabled {
		// No error return here: a failed load leaves obsIdx nil, the hook
		// routes answer 503 and the broker falls back to its own users.
		idx, err := newObserverLoginIndex(st, set.observerLogins.sharedUsernames)
		if err != nil {
			log.Printf("[observer-logins] load logins: %v", err)
		} else {
			a.obsIdx = idx
		}
		if a.sealbox, err = users.NewSecretBox(set.observerLogins.key); err != nil {
			log.Printf("[observer-logins] secret box: %v", err)
			a.sealbox = nil
		}
	}
	return a
}

// initUserManagement builds s.auth when the feature is on. Call it after
// NewServer and before RegisterRoutes. measurementDBPath is passed to
// users.Open as a forbidden path, so users.db can never be the analyzer DB.
// With userManagement.dsn (or DB_DSN_ACCOUNTS) the accounts are in
// PostgreSQL instead, after checkAccountsPG has verified that their role can
// write nothing but its own schema.
func (s *Server) initUserManagement(measurementDBPath string) error {
	if !s.cfg.UserManagementEnabled() {
		if s.cfg.ClientRxRequireLinkedCompanionSet() {
			log.Printf("[users] clientRxCoverage.requireLinkedCompanion is set but userManagement is off: the setting is ignored")
		}
		return nil
	}
	set, err := resolveUserManagement(s.cfg.UserManagement, measurementDBPath, os.Getenv)
	if err != nil {
		return err
	}
	st, err := openAccountStore(s, set, measurementDBPath)
	if err != nil {
		return err
	}
	if err := setAccountsKey(st, set.accountsKey); err != nil {
		st.Close()
		return err
	}
	if set.accountsKey != nil {
		// Values stored before the key was set (users.db without a key).
		if n, err := st.ResealRelaySecrets(); err != nil {
			log.Printf("[notify] seal stored push relay credentials with userManagement.encryptionKey: %v", err)
		} else if n > 0 {
			log.Printf("[notify] sealed %d stored push relay credential(s) with userManagement.encryptionKey", n)
		}
	}
	var m mailer.Mailer
	switch set.provider {
	case "fake":
		m = &mailer.Fake{}
	case "postal":
		m = mailer.NewPostal(set.postalBaseURL, set.postalAPIKey, set.fromEmail, set.fromName)
	case "smtp":
		m = mailer.NewSMTP(set.smtp)
	default:
		m = mailer.NewBrevo(set.brevoAPIKey, set.fromEmail, set.fromName)
	}
	s.auth = newAuthService(set, st, m)
	s.auth.startRelayState(s.cfg.UserManagement.Notifications)
	s.auth.logStartup()
	if sm, ok := m.(*mailer.SMTP); ok {
		s.auth.wg.Add(1)
		go func() {
			defer s.auth.wg.Done()
			s.checkSMTPAtStartup(sm)
		}()
	}
	s.auth.wg.Add(1)
	go func() {
		defer s.auth.wg.Done()
		s.auth.janitor(time.Hour)
	}()
	if st.IsPostgres() {
		s.auth.wg.Add(1)
		go func() {
			defer s.auth.wg.Done()
			s.auth.reloadCachesLoop(pgCacheReloadInterval)
		}()
	}
	if set.notify.enabled {
		s.auth.notify = newNotifier(s.auth, serverNotifySource{s: s}, time.Now)
		s.auth.wg.Add(1)
		go func() {
			defer s.auth.wg.Done()
			s.auth.notify.loop(s.auth.stop, set.notify.interval)
		}()
		s.auth.notify.workers(s.auth.stop, &s.auth.wg)
		log.Printf("[notify] node notifications enabled: every %s, at most %d mails per user and %d in total per 24 hours",
			set.notify.interval, set.notify.perUserPerDay, set.notify.maxMailsPerDay)
	}
	return nil
}

// closeUserManagement stops the janitor and closes users.db. Safe when off.
func (s *Server) closeUserManagement() {
	if s.auth == nil {
		return
	}
	s.auth.stopOnce.Do(func() {
		close(s.auth.stop)
		s.auth.wg.Wait()
		s.auth.waitAudits()
		if err := s.auth.st.Close(); err != nil {
			log.Printf("[users] close: %v", err)
		}
	})
}

// openAccountStore opens the account store: PostgreSQL when set.dsn is
// non-empty (after checkAccountsPG), users.db otherwise. These two calls are
// the server's only writable stores besides the control pool
// (TestUsersOpenIsTheOnlyServerWritePath).
func openAccountStore(s *Server, set *userMgmtSettings, measurementDBPath string) (*users.Store, error) {
	if set.dsn == "" {
		return users.Open(set.dbPath, measurementDBPath)
	}
	if err := s.checkAccountsPG(set.dsn); err != nil {
		return nil, err
	}
	return users.OpenPostgres(set.dsn)
}

// setAccountsKey gives st the box that seals the push relay credentials it
// stores (userManagement.encryptionKey); none without a key.
func setAccountsKey(st *users.Store, key []byte) error {
	if key == nil {
		return nil
	}
	box, err := users.NewSecretBox(key)
	if err != nil {
		return fmt.Errorf("userManagement.encryptionKey: %w", err)
	}
	st.SetSecretBox(box)
	return nil
}

// deliveryStatus reports whether the provider can tell what became of a mail
// after it was accepted. Plain SMTP cannot.
func (a *authService) deliveryStatus() bool {
	return a.set.provider != "smtp"
}

// checkSMTPAtStartup connects and authenticates without sending anything, and
// logs the outcome. A failure does not stop the server. The check is cancelled
// when user management shuts down.
func (s *Server) checkSMTPAtStartup(m *mailer.SMTP) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if s.auth != nil {
		go func() {
			select {
			case <-s.auth.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	if err := m.Check(ctx); err != nil {
		log.Printf("[mail] SMTP check failed: %v", err)
		return
	}
	log.Printf("[mail] SMTP ready: %s", m.Describe())
}

func (a *authService) logStartup() {
	db := absForLog(a.set.dbPath)
	if a.st.IsPostgres() {
		db = "postgres (schema " + users.PostgresSchema + ")" // never the DSN
	}
	log.Printf("[users] user management enabled: db=%s, %d config admin(s), webhook=%v",
		db, len(a.set.adminEmails), a.set.webhookSecret != "")
	if a.set.notify.enabled {
		switch {
		case a.set.accountsKey != nil:
			log.Printf("[notify] push relay credentials in the accounts database are sealed with userManagement.encryptionKey")
		case a.st.IsPostgres():
			log.Printf("[notify] no userManagement.encryptionKey (CORESCOPE_ACCOUNTS_KEY): push relay enrollment is not possible with the accounts in PostgreSQL")
		default:
			log.Printf("[notify] no userManagement.encryptionKey (CORESCOPE_ACCOUNTS_KEY): push relay credentials are stored unsealed in users.db")
		}
	}
	if a.st.IsPostgres() && a.set.backup.enabled {
		log.Printf("[users] accounts are stored in PostgreSQL: no scheduled users backup is written; back them up with pg_dump (schema %s)", users.PostgresSchema)
	}
	admins, err := a.st.List(users.ListFilter{Role: users.RoleAdmin})
	if err != nil {
		log.Printf("[users] list admins: %v", err)
		return
	}
	for _, u := range admins {
		if !a.isConfigAdmin(u.Email) {
			log.Printf("[users] note: admin #%d is not in adminEmails (promoted in the UI, or removed from config)", u.ID)
		}
	}
}

// janitorJobName is the janitor's single-instance lock (users.TryExclusive).
const janitorJobName = "users-janitor"

func (a *authService) janitor(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		a.janitorTick()
		select {
		case <-a.stop:
			return
		case <-t.C:
		}
	}
}

// janitorTick drops this process's refilled rate-limit buckets, then, on
// the one replica holding the janitor lock, prunes the store and takes the
// scheduled backup. Each step is safe to repeat, so a rare overlap (the lock
// lost with its connection) costs only duplicate deletes.
func (a *authService) janitorTick() {
	a.gcLimiters()
	ctx, cancel := context.WithTimeout(context.Background(), exclusiveLockTimeout)
	release, ok := a.janitorJob.acquire(ctx, a.exclusive())
	cancel()
	if !ok {
		return
	}
	defer release()
	a.prune()
	a.maybeBackup(time.Now())
}

// prune deletes expired rows from the store (the janitor, under its lock).
func (a *authService) prune() {
	if _, err := a.st.PruneStalePending(48 * time.Hour); err != nil {
		log.Printf("[users] prune pending: %v", err)
	}
	if _, err := a.st.PruneExpiredSessions(); err != nil {
		log.Printf("[users] prune sessions: %v", err)
	}
	if _, err := a.st.PruneLinkChallenges(); err != nil {
		log.Printf("[users] prune link challenges: %v", err)
	}
	if _, err := a.st.PruneTokens(7 * 24 * time.Hour); err != nil {
		log.Printf("[users] prune tokens: %v", err)
	}
	if _, err := a.st.PruneMail(90 * 24 * time.Hour); err != nil {
		log.Printf("[users] prune mail log: %v", err)
	}
	// Login rows only; every other audit action is kept (admin-dashboard spec).
	if _, err := a.st.PruneAudit([]string{"user.login", "user.login.failed"}, 90*24*time.Hour); err != nil {
		log.Printf("[users] prune login audit: %v", err)
	}
	if _, err := a.st.PruneProposals(proposalRetention); err != nil {
		log.Printf("[users] prune proposals: %v", err)
	}
	if a.st.IsPostgres() {
		ctx, cancel := context.WithTimeout(context.Background(), exclusiveLockTimeout)
		_, err := a.st.PruneRateLimits(ctx, a.now().Add(-a.longestSharedWindow()))
		cancel()
		if err != nil {
			log.Printf("[users] prune rate limits: %v", err)
		}
	}
}

// longestSharedWindow is the longest window stored in rate_limits: the
// shared limiters' periods and the notification claims'. A row whose window
// started longer ago than this before now has ended.
func (a *authService) longestSharedWindow() time.Duration {
	w := notifyClaimWindow
	for _, l := range []*rateLimiter{a.login, a.signup, a.hook, a.settingsPut, a.companion, a.pushLink, a.pushUnlink} {
		if l.per > w {
			w = l.per
		}
	}
	return w
}

// gcLimiters drops this process's fully refilled in-memory buckets.
func (a *authService) gcLimiters() {
	a.login.gc()
	a.signup.gc()
	a.hook.gc()
	a.settingsPut.gc()
	a.companion.gc()
	a.repeater.gc()
	a.pushLink.gc()
	a.pushUnlink.gc()
	a.relayProof.gc()
}

func (a *authService) isConfigAdmin(email string) bool { return a.set.adminEmails[email] }

// refreshApproved reloads the approved hashtag channel names from users.db,
// oldest approval first and capped at maxApproved like the ingestor. The
// mutex spans the read and the store, so concurrent decisions cannot leave
// an older read in place. A failure is logged and keeps the previous
// snapshot. No-op with proposals off.
func (a *authService) refreshApproved() {
	if !a.set.proposals.enabled {
		return
	}
	a.approvedMu.Lock()
	defer a.approvedMu.Unlock()
	list, err := a.st.ApprovedSubjects(users.KindHashtagChannel, a.set.proposals.maxApproved)
	if err != nil {
		log.Printf("[users] load approved channels: %v", err)
		return
	}
	a.approved.Store(&list)
}

// approvedChannels returns the current snapshot; never nil.
func (a *authService) approvedChannels() []string {
	if p := a.approved.Load(); p != nil {
		return *p
	}
	return []string{}
}

// roleFor is the role an address gets on activation.
func (a *authService) roleFor(email string) users.Role {
	if a.isConfigAdmin(email) {
		return users.RoleAdmin
	}
	return users.RoleUser
}

func (a *authService) audit(actor *int64, action string, target *int64, detail map[string]string) {
	if err := a.st.Audit(actor, action, target, detail); err != nil {
		log.Printf("[users] audit %s: %v", action, err)
	}
}

// auditAsync writes an audit row in the background, so neither the write
// nor a locked users.db delays the response. Best-effort: a failure is
// logged by a.audit, and a row is lost if the process stops first.
func (a *authService) auditAsync(actor *int64, action string, target *int64, detail map[string]string) {
	a.auditWG.Add(1)
	go func() {
		defer a.auditWG.Done()
		a.audit(actor, action, target, detail)
	}()
}

// waitAudits blocks until every auditAsync write has finished.
func (a *authService) waitAudits() { a.auditWG.Wait() }

func idPtr(id int64) *int64 { return &id }

// invalidateTokens burns uid's outstanding links of each purpose. A failure
// is logged (user id only) and returned; callers answer 500.
func (a *authService) invalidateTokens(op string, uid int64, ps ...users.Purpose) error {
	for _, p := range ps {
		if err := a.st.InvalidateTokens(uid, p); err != nil {
			log.Printf("[users] %s: invalidate %s tokens for user #%d: %v", op, p, uid, err)
			return err
		}
	}
	return nil
}

// absForLog resolves path for a log line, so a relative users.db path shows
// which file it means; the path as given when it cannot be resolved.
func absForLog(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}
