package login

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPasswordHashAndLegacyVerify(t *testing.T) {
	hashed, err := hashPassword("secret123")
	if err != nil {
		t.Fatal(err)
	}
	if !isHashedPassword(hashed) {
		t.Fatal("hash prefix missing")
	}
	ok, legacy, err := verifyPassword(hashed, "secret123")
	if err != nil || !ok || legacy {
		t.Fatalf("verify hashed: ok=%v legacy=%v err=%v", ok, legacy, err)
	}
	ok, _, _ = verifyPassword(hashed, "wrong")
	if ok {
		t.Fatal("wrong password accepted")
	}
	ok, legacy, err = verifyPassword("plain", "plain")
	if err != nil || !ok || !legacy {
		t.Fatalf("legacy verify failed: ok=%v legacy=%v err=%v", ok, legacy, err)
	}
}

func TestUserFileRoundTripPreservesPassword(t *testing.T) {
	svc := NewLoginService(&config.Config{DataDir: t.TempDir()})
	if err := svc.InitUserInfo(UserInfo{
		Username:    "admin",
		Password:    "first",
		DisplayName: "Admin",
		PhotoURL:    "avatar",
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := svc.readUser()
	if err != nil {
		t.Fatal(err)
	}
	if !isHashedPassword(raw.Password) {
		t.Fatal("password was not hashed on disk")
	}
	info, err := svc.GetUserInfo()
	if err != nil {
		t.Fatal(err)
	}
	if info.Password != "" {
		t.Fatal("password hash leaked to GetUserInfo")
	}

	if err := svc.UpdateUserInfo(UserInfo{Username: "super", DisplayName: "Super"}); err != nil {
		t.Fatal(err)
	}
	after, err := svc.readUser()
	if err != nil {
		t.Fatal(err)
	}
	if after.Username != "super" || after.DisplayName != "Super" {
		t.Fatalf("unexpected user: %+v", after)
	}
	if after.Password != raw.Password {
		t.Fatal("empty password cleared stored hash")
	}
	ok, _, _ := verifyPassword(after.Password, "first")
	if !ok {
		t.Fatal("stored password no longer verifies")
	}

	stat, err := os.Stat(filepath.Join(svc.config.DataDir, "password.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if stat.Mode().Perm() != 0600 {
		t.Fatalf("password file mode = %o, want 600", stat.Mode().Perm())
	}
}

func TestLegacyPlaintextCanBeReadAndUpgradedByVerifyHelper(t *testing.T) {
	svc := NewLoginService(&config.Config{DataDir: t.TempDir()})
	if err := svc.writeUser(UserInfo{Username: "admin", Password: "legacy"}); err != nil {
		t.Fatal(err)
	}
	user, err := svc.readUser()
	if err != nil {
		t.Fatal(err)
	}
	ok, legacy, err := verifyPassword(user.Password, "legacy")
	if err != nil || !ok || !legacy {
		t.Fatalf("legacy file verify failed: ok=%v legacy=%v", ok, legacy)
	}
}

func TestInitFirstLifecycle(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewLoginService(cfg, db)
	if initialized, err := svc.IsInitialized(); err != nil || initialized {
		t.Fatalf("fresh state initialized=%v err=%v", initialized, err)
	}
	if err := svc.InitFirst(UserInfo{Username: "", Password: "x"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid input err = %v", err)
	}
	if err := svc.InitFirst(UserInfo{Username: "admin", Password: "first"}); err != nil {
		t.Fatal(err)
	}
	if initialized, err := svc.IsInitialized(); err != nil || !initialized {
		t.Fatalf("after init initialized=%v err=%v", initialized, err)
	}
	if err := svc.InitFirst(UserInfo{Username: "other", Password: "second"}); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("second init err = %v", err)
	}
	user, err := svc.readUser()
	if err != nil {
		t.Fatal(err)
	}
	if user.Username != "admin" || !isHashedPassword(user.Password) {
		t.Fatalf("unexpected user: %+v", user)
	}
}

func TestLegacyMarkerFileCountsAsInitialized(t *testing.T) {
	svc := NewLoginService(&config.Config{DataDir: t.TempDir()})
	if initialized, err := svc.IsInitialized(); err != nil || initialized {
		t.Fatalf("fresh state initialized=%v err=%v", initialized, err)
	}
	if err := os.WriteFile(filepath.Join(svc.config.DataDir, "first"), []byte("TRUE"), 0600); err != nil {
		t.Fatal(err)
	}
	if initialized, err := svc.IsInitialized(); err != nil || !initialized {
		t.Fatalf("marker state initialized=%v err=%v", initialized, err)
	}
}
