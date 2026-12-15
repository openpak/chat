// Package service is chat's rules on top of the store: who may talk, what a
// message may carry, and the announcement every send produces. The service is
// the only writer; the gRPC and HTTP surfaces are thin maps onto it.
package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"openpak/chat/internal/core"
	"openpak/chat/internal/store"
)

// MaxBodyBytes is what a message may carry. A painting or screenshot is its
// console's encoding, base64: the store is neutral about the bytes, not about
// the size.
const MaxBodyBytes = 64 << 10

var (
	ErrNotAllowed = errors.New("chat: only friends can talk")
	ErrEmptyBody  = errors.New("chat: empty message")
	ErrTooLarge   = errors.New("chat: message too large")
	ErrSameTalker = errors.New("chat: a message needs two accounts")
	ErrBadAccount = errors.New("chat: account ids are UUIDs")
)

type Service struct {
	Schedule        Schedule
	CommunityPaused bool
	WarningStart    time.Time
	Store           *pgxpool.Pool
	Core            *core.Client
	// TitleRatePerMinute caps title messages per sender (0 = the default).
	TitleRatePerMinute int

	limiter rateLimiter
}

// Send applies the rules, stores, and announces. duplicate is true when the
// dedup key had already stored this exact message; nothing is re-announced.
func (s *Service) Send(ctx context.Context, from, to, kind, body, dedupKey string) (store.Message, bool, error) {
	return s.SendReply(ctx, from, to, kind, body, dedupKey, 0)
}
func (s *Service) SendReply(ctx context.Context, from, to, kind, body, dedupKey string, replyTo int64) (store.Message, bool, error) {
	return s.SendFile(ctx, from, to, kind, body, dedupKey, replyTo, "", nil)
}
func (s *Service) SendFile(ctx context.Context, from, to, kind, body, dedupKey string, replyTo int64, filename string, attachment []byte) (store.Message, bool, error) {
	if filename != "" || attachment != nil {
		if kind != "" && kind != "text" {
			return store.Message{}, false, store.ErrUnknownKind
		}
		ok, err := s.Core.MayTalk(ctx, from, to)
		if err != nil {
			return store.Message{}, false, err
		}
		if !ok {
			return store.Message{}, false, ErrNotAllowed
		}
		file := Command{Action: "send", Filename: filename, Attachment: attachment}
		if !s.limiter.allow("private-upload:"+from, 12, time.Now()) || file.validateAttachment() != nil {
			return store.Message{}, false, ErrTooLarge
		}
		attachment = file.Attachment
		if strings.TrimSpace(body) == "" {
			body = filename
		}
	}
	if replyTo < 0 || replyTo > 0 && kind != "" && kind != "text" {
		return store.Message{}, false, store.ErrUnknownKind
	}
	if from == "" || to == "" {
		return store.Message{}, false, ErrSameTalker
	}
	if from == to {
		return store.Message{}, false, ErrSameTalker
	}
	if strings.TrimSpace(body) == "" {
		return store.Message{}, false, ErrEmptyBody
	}
	if len(body) > MaxBodyBytes {
		return store.Message{}, false, ErrTooLarge
	}
	ok, err := s.Core.Friends(ctx, from, to)
	if err != nil {
		return store.Message{}, false, fmt.Errorf("chat: friendship: %w", err)
	}
	if !ok {
		return store.Message{}, false, ErrNotAllowed
	}
	m, duplicate, err := store.Insert(ctx, s.Store, from, to, kind, body, dedupKey, replyTo, filename, attachment)
	if err != nil {
		return store.Message{}, false, err
	}
	if !duplicate {
		// The message exists the moment Insert returns; the announcement is
		// how consoles hear about it now instead of at their next sync. A
		// failed announcement is logged, never fatal: every surface's
		// conversation view still finds the message here.
		acx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if err := s.Core.Announce(acx, m.ID, to); err != nil {
			log.Printf("chat: announce message %d to %s: %v (visible on next sync)", m.ID, to, err)
		}
		cancel()
	}
	return m, duplicate, nil
}

func (s *Service) Message(ctx context.Context, id int64) (store.Message, error) {
	return store.ByID(ctx, s.Store, id)
}

// Conversation returns the exchange between account and peer. The reader may
// always read their own side; strangers' conversations are unreachable by
// construction (one of the two must be the caller).
func (s *Service) Conversation(ctx context.Context, account, peer string, afterID int64, limit int32) ([]store.Message, error) {
	return s.History(ctx, account, peer, afterID, limit, false)
}
func (s *Service) History(ctx context.Context, account, peer string, afterID int64, limit int32, sync bool) ([]store.Message, error) {
	if account == "" || peer == "" || account == peer {
		return nil, ErrSameTalker
	}
	return store.History(ctx, s.Store, account, peer, afterID, limit, sync)
}

func (s *Service) Conversations(ctx context.Context, account string) ([]store.ConversationHead, error) {
	return store.Conversations(ctx, s.Store, account)
}

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// EraseAccount deletes every message to or from the account, social and title
// messages both, and returns the two counts. Idempotent.
func (s *Service) EraseAccount(ctx context.Context, account string) (messages, titleMessages int64, err error) {
	if !uuidRE.MatchString(account) {
		return 0, 0, ErrBadAccount
	}
	return store.DeleteForAccount(ctx, s.Store, account)
}

func (s *Service) Change(ctx context.Context, a, b string, id int64, action, value string) (store.Message, error) {
	if !uuidRE.MatchString(a) || !uuidRE.MatchString(b) || strings.EqualFold(a, b) || id < 1 {
		return store.Message{}, ErrBadAccount
	}
	switch action {
	case "edit":
		if strings.TrimSpace(value) == "" {
			return store.Message{}, ErrEmptyBody
		}
		if len(value) > MaxBodyBytes {
			return store.Message{}, ErrTooLarge
		}
	case "react", "react_add", "react_remove":
		if !(action == "react" && value == "") && !allowedReactions[value] {
			return store.Message{}, store.ErrUnknownKind
		}
	case "pin", "unpin", "delete":
		value = ""
	default:
		return store.Message{}, store.ErrUnknownKind
	}
	if action != "delete" {
		ok, err := s.Core.Friends(ctx, a, b)
		if err != nil {
			return store.Message{}, err
		}
		if !ok {
			return store.Message{}, ErrNotAllowed
		}
	}
	return store.Change(ctx, s.Store, a, b, id, action, value)
}

// Read only changes the recipient's inbox. No announcement or sender receipt.
func (s *Service) Read(ctx context.Context, account, peer string, through int64) error {
	if !uuidRE.MatchString(account) || !uuidRE.MatchString(peer) || through < 1 {
		return ErrBadAccount
	}
	return store.Read(ctx, s.Store, account, peer, through)
}
