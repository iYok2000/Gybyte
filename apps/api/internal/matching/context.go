package matching

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// TextContext is what is remembered about a chat message that contained house numbers.
// Only the extracted candidates are stored, never the message text, and only for a short
// TTL (TEXT_CONTEXT_TTL, default 10 minutes).
type TextContext struct {
	MessageID       string    `json:"m"`
	At              time.Time `json:"t"`
	Candidates      []string  `json:"c"`
	QuotedMessageID string    `json:"q,omitempty"`
}

type ContextStore struct {
	rdb *redis.Client
	ttl time.Duration
}

func NewContextStore(rdb *redis.Client, ttl time.Duration) *ContextStore {
	return &ContextStore{rdb: rdb, ttl: ttl}
}

func ctxKey(villageID, groupID, userID string) string {
	return fmt.Sprintf("mctx:%s:%s:%s", villageID, groupID, userID)
}

func (s *ContextStore) Record(ctx context.Context, villageID, groupID, userID string, tc TextContext) error {
	b, err := json.Marshal(tc)
	if err != nil {
		return err
	}
	k := ctxKey(villageID, groupID, userID)
	pipe := s.rdb.TxPipeline()
	pipe.LPush(ctx, k, b)
	pipe.LTrim(ctx, k, 0, 19)
	pipe.Expire(ctx, k, s.ttl)
	_, err = pipe.Exec(ctx)
	return err
}

// Between returns remembered messages with from <= At <= to that have not been used to
// match an earlier slip, newest first.
func (s *ContextStore) Between(ctx context.Context, villageID, groupID, userID string, from, to time.Time) ([]TextContext, error) {
	k := ctxKey(villageID, groupID, userID)
	raw, err := s.rdb.LRange(ctx, k, 0, -1).Result()
	if err != nil {
		return nil, err
	}
	used, err := s.rdb.SMembers(ctx, k+":used").Result()
	if err != nil {
		return nil, err
	}
	isUsed := map[string]bool{}
	for _, id := range used {
		isUsed[id] = true
	}
	var out []TextContext
	for _, r := range raw {
		var tc TextContext
		if json.Unmarshal([]byte(r), &tc) != nil || isUsed[tc.MessageID] {
			continue
		}
		if !tc.At.Before(from) && !tc.At.After(to) {
			out = append(out, tc)
		}
	}
	return out, nil
}

// MarkUsed records that these messages already decided a slip, so a later slip from the
// same resident does not reuse the same house number.
func (s *ContextStore) MarkUsed(ctx context.Context, villageID, groupID, userID string, messageIDs ...string) error {
	if len(messageIDs) == 0 {
		return nil
	}
	k := ctxKey(villageID, groupID, userID) + ":used"
	members := make([]any, len(messageIDs))
	for i, id := range messageIDs {
		members[i] = id
	}
	pipe := s.rdb.TxPipeline()
	pipe.SAdd(ctx, k, members...)
	pipe.Expire(ctx, k, s.ttl)
	_, err := pipe.Exec(ctx)
	return err
}
