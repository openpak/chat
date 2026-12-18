package service

import (
	"context"
	"errors"
	"testing"
)

func TestMemberModerationValidation(t *testing.T) {
	s := &Service{}
	ctx := context.Background()

	if _, err := s.MemberModeration(ctx, "not-a-uuid"); !errors.Is(err, ErrBadAccount) {
		t.Fatalf("expected ErrBadAccount, got %v", err)
	}
	if _, err := s.ModerateMember(ctx, "11111111-1111-1111-1111-111111111111", "11111111-1111-1111-1111-111111111111", "warn", 0, "self"); !errors.Is(err, ErrForbiddenMod) {
		t.Fatalf("expected ErrForbiddenMod for self action, got %v", err)
	}
	if _, err := s.ModerateMember(ctx, "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "bogus", 0, "reason"); !errors.Is(err, ErrInvalidMod) {
		t.Fatalf("expected ErrInvalidMod for invalid action, got %v", err)
	}
	if _, err := s.ModerateMember(ctx, "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "restrict", 0, "mute"); !errors.Is(err, ErrInvalidMod) {
		t.Fatalf("expected ErrInvalidMod for 0 hours, got %v", err)
	}
}
