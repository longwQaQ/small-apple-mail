package providers

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"small-apple-mail/internal/app/domain"
	"small-apple-mail/internal/app/protocol"
	"small-apple-mail/internal/app/repository"
)

func messageSyncFixture(t *testing.T) (*repository.Store, domain.Account, domain.Mailbox) {
	t.Helper()
	ctx := t.Context()
	s, err := repository.Open(ctx, filepath.Join(t.TempDir(), "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	a, err := s.CreateAccount(ctx, "owner@example.invalid", "", "")
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.CreateMailbox(ctx, a.ID, "alias@example.invalid", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpsertConnection(ctx, a.ID, domain.ConnectionIMAP, domain.ConnectionHealthy, "", `{"email":"owner@example.invalid","app_password":"fixture"}`, ""); err != nil {
		t.Fatal(err)
	}
	return s, a, m
}

func TestMessageSyncKeepsNewsletterOutOfVerificationCleanup(t *testing.T) {
	ctx := t.Context()
	s, a, m := messageSyncFixture(t)
	fetch := func(context.Context, protocol.LoginState, []protocol.Mailbox, time.Time, protocol.IMAPCursor) (protocol.IMAPSyncResult, error) {
		return protocol.IMAPSyncResult{
			Cursor: protocol.IMAPCursor{UIDValidity: "7", LastUID: "2"},
			MessagesByMailbox: map[string][]protocol.ICloudSyncedMessage{m.ID: {
				{RemoteID: "imap:1", Subject: "Newsletter", Body: "Join 100000 readers."},
				{RemoteID: "imap:2", Subject: "Your verification code", Body: "100000"},
			}},
		}, nil
	}
	if n, err := syncAccountMessages(ctx, s, a.ID, 0, fetch); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	rows, total, err := s.ListInbox(ctx, repository.InboxFilter{Kind: "ordinary", Page: 1, PageSize: 10})
	if err != nil || total != 1 || len(rows) != 1 || rows[0].Subject != "Newsletter" {
		t.Fatalf("普通邮件分类错误，数量 %d，错误 %v", total, err)
	}
	ids, err := s.RemoteVerificationMessageIDs(ctx, a.ID)
	if err != nil || len(ids) != 1 || ids[0] != "imap:2" {
		t.Fatalf("验证码清理范围错误，邮件标识 %v，错误 %v", ids, err)
	}
}

func TestMessageSyncCatchesUpPagesAndResumesPersistedCursor(t *testing.T) {
	ctx := t.Context()
	s, a, m := messageSyncFixture(t)
	calls := 0
	fetch := func(_ context.Context, _ protocol.LoginState, _ []protocol.Mailbox, _ time.Time, cursor protocol.IMAPCursor) (protocol.IMAPSyncResult, error) {
		expected := []string{"", "200", "400", "401"}
		if calls >= len(expected) || cursor.LastUID != expected[calls] {
			t.Fatalf("错误的分页游标 call=%d cursor=%+v", calls, cursor)
		}
		calls++
		last := fmt.Sprint(calls * 200)
		if calls >= 3 {
			last = "401"
		}
		rows := map[string][]protocol.ICloudSyncedMessage{}
		if calls <= 3 {
			rows[m.ID] = []protocol.ICloudSyncedMessage{{RemoteID: "imap:" + last, Subject: "Verification code", Body: "code: 654321", ReceivedAt: time.Now()}}
		}
		return protocol.IMAPSyncResult{Cursor: protocol.IMAPCursor{UIDValidity: "7", LastUID: last}, HasMore: calls < 3, MessagesByMailbox: rows}, nil
	}
	n, err := syncAccountMessages(ctx, s, a.ID, 0, fetch)
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
	n, err = syncAccountMessages(ctx, s, a.ID, 0, fetch)
	if err != nil || n != 0 || calls != 4 {
		t.Fatal(n, calls, err)
	}
	rows, _ := s.ListMessages(ctx, m.ID, 10)
	if len(rows) != 3 {
		t.Fatal(rows)
	}
}
