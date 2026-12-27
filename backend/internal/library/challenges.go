package library

import (
	"context"
	"crypto/rand"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	challengeTTLMs = 10 * 60 * 1000
	// maxPendingChallenges 限制内存中未消费挑战数量，防止大量 probe 撑爆内存。
	maxPendingChallenges = 4096
)

type challengeState struct {
	ID        string
	UserID    string
	BlobHash  string
	Size      int64
	Nonce     string
	Indices   []int
	CreatedAt int64
	Passed    bool
}

var (
	challengeMu sync.Mutex
	challenges  = map[string]*challengeState{}
)

func cleanupChallengesLocked(now int64) {
	for id, challenge := range challenges {
		if now-challenge.CreatedAt > challengeTTLMs {
			delete(challenges, id)
		}
	}
	for len(challenges) >= maxPendingChallenges {
		oldestID := ""
		oldestAt := int64(0)
		for id, challenge := range challenges {
			if oldestID == "" || challenge.CreatedAt < oldestAt {
				oldestID = id
				oldestAt = challenge.CreatedAt
			}
		}
		if oldestID == "" {
			break
		}
		delete(challenges, oldestID)
	}
}

// CleanupExpiredChallenges 主动清理过期/超量的挑战记录，供后台定时调用。
func CleanupExpiredChallenges() {
	challengeMu.Lock()
	cleanupChallengesLocked(timeutil.NowMs())
	challengeMu.Unlock()
}

// StartChallengeJanitor 启动挑战清理协程直到 ctx 结束。
func StartChallengeJanitor(ctx context.Context) {
	if ctx == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				CleanupExpiredChallenges()
			}
		}
	}()
}

// ProbeChallenge 是探测命中后返回给客户端的块挑战。
type ProbeChallenge struct {
	ID        string `json:"id"`
	Nonce     string `json:"nonce"`
	BlockSize int64  `json:"blockSize"`
	Indices   []int  `json:"indices"`
}

// ProbeResult 是 /probe 的响应。
type ProbeResult struct {
	Match     bool            `json:"match"`
	Challenge *ProbeChallenge `json:"challenge,omitempty"`
}

// ChallengeResponse 是客户端提交的单个挑战块响应。
type ChallengeResponse struct {
	Index int    `json:"index"`
	Hash  string `json:"hash"`
}

// BlobInfo 是挑战消费后返回的 blob 信息。
type BlobInfo struct {
	Hash string
	Size int64
	Mime string
}

func randomIndexInt(max int) (int, error) {
	if max <= 1 {
		return 0, nil
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0, err
	}
	return int(n.Int64()), nil
}

// Probe 按大小 + 简单哈希探测文件库是否已有对应 blob，命中后返回块挑战。
func (s *Service) Probe(ctx context.Context, userID string, size int64, quickHash string, maxBytes ...int64) (*ProbeResult, error) {
	challengeMu.Lock()
	cleanupChallengesLocked(timeutil.NowMs())
	challengeMu.Unlock()

	if size <= 0 || size > s.MaxLibraryBytes(maxBytes...) {
		return nil, apperr.BadRequest("文件大小不正确")
	}
	if !IsBlobHash(quickHash) {
		return nil, apperr.BadRequest("文件校验信息不正确")
	}

	blob, err := s.blobByQuick(ctx, quickHash, size)
	if err != nil {
		return nil, err
	}
	if blob == nil {
		return &ProbeResult{Match: false}, nil
	}
	path, err := s.BlobPath(blob.Hash)
	if err != nil {
		return nil, err
	}
	if !blobFileExists(path) {
		return &ProbeResult{Match: false}, nil
	}

	total := BlockCount(blob.Size)
	wanted := ChallengeBlockCount
	if total < wanted {
		wanted = total
	}
	indexSet := map[int]struct{}{}
	for len(indexSet) < wanted {
		idx, err := randomIndexInt(total)
		if err != nil {
			return nil, err
		}
		indexSet[idx] = struct{}{}
	}
	indices := make([]int, 0, len(indexSet))
	for idx := range indexSet {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	id := randomHex(16)
	nonce := randomHex(16)
	challenge := &challengeState{
		ID:        id,
		UserID:    userID,
		BlobHash:  blob.Hash,
		Size:      blob.Size,
		Nonce:     nonce,
		Indices:   append([]int(nil), indices...),
		CreatedAt: timeutil.NowMs(),
	}
	challengeMu.Lock()
	cleanupChallengesLocked(timeutil.NowMs())
	challenges[id] = challenge
	challengeMu.Unlock()

	return &ProbeResult{
		Match: true,
		Challenge: &ProbeChallenge{
			ID:        id,
			Nonce:     nonce,
			BlockSize: ChallengeBlockBytes,
			Indices:   indices,
		},
	}, nil
}

// VerifyChallenge 校验客户端提交的块响应。
func (s *Service) VerifyChallenge(ctx context.Context, userID, challengeID string, responses []ChallengeResponse) (bool, error) {
	now := timeutil.NowMs()
	challengeMu.Lock()
	cleanupChallengesLocked(now)
	challenge := challenges[challengeID]
	if challenge == nil || challenge.UserID != userID {
		challengeMu.Unlock()
		return false, apperr.BadRequest("校验已过期，请重试")
	}
	indices := append([]int(nil), challenge.Indices...)
	blobHash := challenge.BlobHash
	nonce := challenge.Nonce
	challengeMu.Unlock()

	fail := func() (bool, error) {
		challengeMu.Lock()
		if challenges[challengeID] == challenge {
			delete(challenges, challengeID)
		}
		challengeMu.Unlock()
		return false, nil
	}

	expected := make(map[int]struct{}, len(indices))
	for _, idx := range indices {
		expected[idx] = struct{}{}
	}
	received := make(map[int]string, len(responses))
	for _, item := range responses {
		if _, ok := expected[item.Index]; !ok {
			return fail()
		}
		received[item.Index] = strings.ToLower(item.Hash)
	}
	if len(received) != len(expected) {
		return fail()
	}

	blob, err := s.blobByHash(ctx, blobHash)
	if err != nil {
		return false, err
	}
	if blob == nil {
		return fail()
	}
	path, err := s.BlobPath(blob.Hash)
	if err != nil {
		return fail()
	}
	for _, idx := range indices {
		actual, hashErr := BlockChallengeHash(path, idx, ChallengeBlockBytes, nonce)
		if hashErr != nil {
			return fail()
		}
		if actual != received[idx] {
			return fail()
		}
	}

	challengeMu.Lock()
	cleanupChallengesLocked(timeutil.NowMs())
	current := challenges[challengeID]
	if current != challenge {
		challengeMu.Unlock()
		return false, nil
	}
	challenge.Passed = true
	challengeMu.Unlock()
	return true, nil
}

// ConsumeChallenge 消费已通过的挑战并返回 blob 信息；哈希不匹配返回 nil, nil。
func (s *Service) ConsumeChallenge(ctx context.Context, userID, challengeID, fullHash string) (*BlobInfo, error) {
	blob, _, err := s.consumeChallenge(ctx, userID, challengeID, fullHash, false)
	return blob, err
}

// ConsumeChallengePinned 消费挑战并立即建立临时保护引用，直到调用方显式移除。
func (s *Service) ConsumeChallengePinned(ctx context.Context, userID, challengeID, fullHash string) (*BlobInfo, string, error) {
	return s.consumeChallenge(ctx, userID, challengeID, fullHash, true)
}

func (s *Service) consumeChallenge(ctx context.Context, userID, challengeID, fullHash string, pin bool) (*BlobInfo, string, error) {
	challengeMu.Lock()
	cleanupChallengesLocked(timeutil.NowMs())
	challenge := challenges[challengeID]
	if challenge == nil || challenge.UserID != userID || !challenge.Passed {
		challengeMu.Unlock()
		return nil, "", apperr.BadRequest("校验未通过或已过期，请重试")
	}
	delete(challenges, challengeID)
	blobHash := challenge.BlobHash
	challengeMu.Unlock()

	if !IsBlobHash(fullHash) || fullHash != blobHash {
		return nil, "", nil
	}
	blob, err := s.blobByHash(ctx, fullHash)
	if err != nil {
		return nil, "", err
	}
	if blob == nil {
		return nil, "", nil
	}
	pinID := ""
	if pin {
		pinID = "instant:" + challengeID
		if err := s.SetRef(ctx, InstantPinOwner, pinID, userID, blob.Hash); err != nil {
			return nil, "", err
		}
	}
	return &BlobInfo{Hash: blob.Hash, Size: blob.Size, Mime: blob.Mime}, pinID, nil
}
