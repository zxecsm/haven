package httpapi

import (
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/secret"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	subsonicFailureWindowMs int64 = 10 * 60 * 1000
	subsonicFailureLimit          = 20
)

type subsonicAuthBucket struct {
	count   int
	resetAt int64
}

type subsonicAuthTracker struct {
	mu      sync.Mutex
	buckets map[string]subsonicAuthBucket
}

func newSubsonicAuthTracker() *subsonicAuthTracker {
	return &subsonicAuthTracker{buckets: make(map[string]subsonicAuthBucket)}
}

func (t *subsonicAuthTracker) isLocked(key string) bool {
	now := timeutil.NowMs()
	t.mu.Lock()
	defer t.mu.Unlock()
	bucket, ok := t.buckets[key]
	if !ok || bucket.resetAt <= now {
		delete(t.buckets, key)
		return false
	}
	return bucket.count >= subsonicFailureLimit
}

func (t *subsonicAuthTracker) recordFailure(key string) {
	now := timeutil.NowMs()
	t.mu.Lock()
	defer t.mu.Unlock()
	bucket, ok := t.buckets[key]
	if !ok || bucket.resetAt <= now {
		t.buckets[key] = subsonicAuthBucket{count: 1, resetAt: now + subsonicFailureWindowMs}
		return
	}
	bucket.count++
	t.buckets[key] = bucket
}

func (t *subsonicAuthTracker) clear(key string) {
	t.mu.Lock()
	delete(t.buckets, key)
	t.mu.Unlock()
}

var subsonicTrackers sync.Map // map[*serverState]*subsonicAuthTracker

func (s *serverState) subsonicTracker() *subsonicAuthTracker {
	if v, ok := subsonicTrackers.Load(s); ok {
		if tracker, ok := v.(*subsonicAuthTracker); ok {
			return tracker
		}
	}
	tracker := newSubsonicAuthTracker()
	actual, _ := subsonicTrackers.LoadOrStore(s, tracker)
	return actual.(*subsonicAuthTracker)
}

type subsonicSession struct {
	row         *db.UserRow
	userId      string
	username    string
	displayName string
	includeAll  bool
}

type subsonicAccountRow struct {
	userID      string
	passwordEnc string
	enabled     int
	createdAt   int64
	updatedAt   int64
}

func (s *serverState) subsonicFindAccount(userID string) (*subsonicAccountRow, error) {
	var row subsonicAccountRow
	err := s.db.SQL.QueryRowContext(
		s.subsonicContext(),
		"SELECT user_id, password_enc, enabled, created_at, updated_at FROM music_subsonic_account WHERE user_id = ?",
		userID,
	).Scan(&row.userID, &row.passwordEnc, &row.enabled, &row.createdAt, &row.updatedAt)
	if err != nil {
		if subsonicIsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

func subsonicSameSecret(given, expected string) bool {
	left := sha256.Sum256([]byte(given))
	right := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(left[:], right[:]) == 1
}

func subsonicWrongCredentials() *subsonicError {
	return subsonicNewError(subsonicErrorWrongCreds, "Wrong username or password")
}

func (s *serverState) subsonicAuthenticate(c *gin.Context, params *subsonicParams) (*subsonicSession, error) {
	username, ok := params.get("u")
	if !ok || username == "" {
		return nil, subsonicMissingParam("u")
	}
	password, hasPassword := params.get("p")
	token, hasToken := params.get("t")
	salt, hasSalt := params.get("s")
	ip := requestClientIP(c)
	authKey := strings.ToLower(username) + ":" + ip
	tracker := s.subsonicTracker()

	if tracker.isLocked(authKey) {
		return nil, subsonicWrongCredentials()
	}

	offered := 0
	if hasPassword {
		offered++
	}
	if hasToken || hasSalt {
		offered++
	}
	if offered > 1 {
		return nil, subsonicNewError(subsonicErrorConflict, "Send one of p, or t with s — not both")
	}
	if offered == 0 {
		return nil, subsonicMissingParam("p, t with s")
	}

	row, err := s.db.Users.FindByUsername(c.Request.Context(), username)
	if err != nil {
		return nil, err
	}
	if row == nil || row.Status != "active" {
		tracker.recordFailure(authKey)
		return nil, subsonicWrongCredentials()
	}

	account, err := s.subsonicFindAccount(row.ID)
	if err != nil {
		return nil, err
	}
	if account == nil || account.enabled != 1 {
		tracker.recordFailure(authKey)
		return nil, subsonicWrongCredentials()
	}

	secretValue := ""
	if s.config != nil {
		cfg := s.config.Get()
		if decoded, err := secret.Decrypt[struct {
			Password string `json:"password"`
		}](account.passwordEnc, cfg.SecretKeys.Keys); err == nil {
			secretValue = strings.TrimSpace(decoded.Password)
		}
	}
	if secretValue == "" {
		tracker.recordFailure(authKey)
		return nil, subsonicWrongCredentials()
	}

	matched := false
	if hasPassword {
		if strings.HasPrefix(password, "enc:") {
			if decoded, ok := subsonicHexDecode(password[4:]); ok {
				matched = subsonicSameSecret(decoded, secretValue)
			}
		} else {
			matched = subsonicSameSecret(password, secretValue)
		}
	} else {
		if !hasToken {
			return nil, subsonicMissingParam("t")
		}
		if !hasSalt {
			return nil, subsonicMissingParam("s")
		}
		if salt == "" || len(salt) > 128 {
			tracker.recordFailure(authKey)
			return nil, subsonicWrongCredentials()
		}
		sum := md5.Sum([]byte(secretValue + salt))
		expected := hex.EncodeToString(sum[:])
		matched = subsonicSameSecret(strings.ToLower(token), expected)
	}

	if !matched {
		tracker.recordFailure(authKey)
		return nil, subsonicWrongCredentials()
	}

	// Subsonic salts are generated by clients and many clients cache and reuse
	// the same token + salt; never reject repeated salts.
	tracker.clear(authKey)

	displayName := row.DisplayName
	if displayName == "" {
		displayName = row.Username
	}
	return &subsonicSession{
		row:         row,
		userId:      row.ID,
		username:    row.Username,
		displayName: displayName,
		includeAll:  row.IsSuperadmin == 1 || row.Role == "superadmin",
	}, nil
}
