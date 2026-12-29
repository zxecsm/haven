package db

import (
	"context"
	"testing"

	"github.com/zxecsm/haven/backend/internal/utils/id"
)

func TestTwoFactorRecoveryCodeRepo(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	row, err := d.Users.Create(ctx, CreateUserInput{
		ID: id.New(), Username: "rcuser", DisplayName: "RC", PasswordHash: "x",
	})
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := d.Users.EnableTwoFactorWithRecoveryCodes(ctx, row.ID, "SECRET", []string{"h1", "h2", "h3"})
	if err != nil || enabled.TwoFAEnabled != 1 || enabled.TwoFASecret != "SECRET" {
		t.Fatalf("enable row=%+v err=%v", enabled, err)
	}
	if n, err := d.Users.CountTwoFactorRecoveryCodes(ctx, row.ID); err != nil || n != 3 {
		t.Fatalf("count=%d err=%v", n, err)
	}
	ok, err := d.Users.ConsumeTwoFactorRecoveryCode(ctx, row.ID, "h2")
	if err != nil || !ok {
		t.Fatalf("consume ok=%v err=%v", ok, err)
	}
	if n, _ := d.Users.CountTwoFactorRecoveryCodes(ctx, row.ID); n != 2 {
		t.Fatalf("count after consume=%d", n)
	}
	if ok, _ := d.Users.ConsumeTwoFactorRecoveryCode(ctx, row.ID, "h2"); ok {
		t.Fatal("reused recovery code should be rejected")
	}
	if err := d.Users.ReplaceTwoFactorRecoveryCodes(ctx, row.ID, []string{"n1"}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := d.Users.ConsumeTwoFactorRecoveryCode(ctx, row.ID, "h1"); ok {
		t.Fatal("old recovery code should be invalid after regenerate")
	}
	if n, _ := d.Users.CountTwoFactorRecoveryCodes(ctx, row.ID); n != 1 {
		t.Fatalf("count after replace=%d", n)
	}
	if _, err := d.Users.SetTwoFactor(ctx, row.ID, "", false); err != nil {
		t.Fatal(err)
	}
	if n, _ := d.Users.CountTwoFactorRecoveryCodes(ctx, row.ID); n != 0 {
		t.Fatal("disabling 2fa should clear recovery codes")
	}
	if _, err := d.Users.EnableTwoFactorWithRecoveryCodes(ctx, row.ID, "SECRET2", []string{"c1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Users.Remove(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := d.Users.CountTwoFactorRecoveryCodes(ctx, row.ID); n != 0 {
		t.Fatal("deleting user should cascade recovery codes")
	}
}
