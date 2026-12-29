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
	// 单 IP+用户名维度与账号维度分别限制；账号维度阈值更高，避免多 IP 撞库。
	subsonicIPFailureLimit      = 20
	subsonicAccountFailureLimit = 60
	// 与全局限流器一致的桶上限保护，避免大量随机用户名把内存撑大。
	subsonicAuthBucketMax = 10000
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

func (t *subsonicAuthTracker) isLocked(key string, limit int) bool {
	if key == "" || limit <= 0 {
		return false
	}
	now := timeutil.NowMs()
	t.mu.Lock()
	defer t.mu.Unlock()
	bucket, ok := t.buckets[key]
	if !ok || bucket.resetAt <= now {
		delete(t.buckets, key)
		return false
	}
	return bucket.count >= limit
}

func (t *subsonicAuthTracker) recordFailure(keys ...string) {
	now := timeutil.NowMs()
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.buckets) > subsonicAuthBucketMax {
		for k, b := range t.buckets {
			if b.resetAt <= now {
				delete(t.buckets, k)
			}
		}
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		bucket, ok := t.buckets[key]
		if !ok || bucket.resetAt <= now {
			t.buckets[key] = subsonicAuthBucket{count: 1, resetAt: now + subsonicFailureWindowMs}
			continue
		}
		bucket.count++
		t.buckets[key] = bucket
	}
}

func (t *subsonicAuthTracker) clear(keys ...string) {
	t.mu.Lock()
	for _, key := range keys {
		delete(t.buckets, key)
	}
	t.mu.Unlock()
}

func (s *serverState) subsonicAuthTracker() *subsonicAuthTracker {
	if s.subsonicAuth == nil {
		s.subsonicAuth = newSubsonicAuthTracker()
	}
	return s.subsonicAuth
}

func subsonicFailureKeys(username, ip string) (string, string) {
	lower := strings.ToLower(username)
	return "ip:" + lower + ":" + ip, "acct:" + lower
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
	ipKey, accountKey := subsonicFailureKeys(username, ip)
	tracker := s.subsonicAuthTracker()

	if tracker.isLocked(ipKey, subsonicIPFailureLimit) ||
		tracker.isLocked(accountKey, subsonicAccountFailureLimit) {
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
		tracker.recordFailure(ipKey, accountKey)
		return nil, subsonicWrongCredentials()
	}

	account, err := s.subsonicFindAccount(row.ID)
	if err != nil {
		return nil, err
	}
	if account == nil || account.enabled != 1 {
		tracker.recordFailure(ipKey, accountKey)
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
		tracker.recordFailure(ipKey, accountKey)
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
			tracker.recordFailure(ipKey, accountKey)
			return nil, subsonicWrongCredentials()
		}
		sum := md5.Sum([]byte(secretValue + salt))
		expected := hex.EncodeToString(sum[:])
		matched = subsonicSameSecret(strings.ToLower(token), expected)
	}

	if !matched {
		tracker.recordFailure(ipKey, accountKey)
		return nil, subsonicWrongCredentials()
	}

	// Subsonic salts are generated by clients and many clients cache and reuse
	// the same token + salt; never reject repeated salts.
	tracker.clear(ipKey, accountKey)

	displayName := row.DisplayName
	if displayName == "" {
		displayName = row.Username
	}
	return &subsonicSession{
		row:         row,
		userId:      row.ID,
		username:    row.Username,
		displayName: displayName,
		includeAll:  false,
	}, nil
}
