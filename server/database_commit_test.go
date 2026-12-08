package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDatabaseCommitSurvivesDirectorySyncError(t *testing.T) {
	oldPath := dbFile
	t.Cleanup(func() { dbFile = oldPath })
	dbFile = filepath.Join(t.TempDir(), "passwords.json")
	if err := saveDatabase(&Database{Passwords: map[string]*PasswordEntry{"test": {Label: "old"}}}); err != nil {
		t.Fatal(err)
	}
	next := &Database{Passwords: map[string]*PasswordEntry{"test": {Label: "new"}}}
	if err := saveDatabaseWithDirSync(next, func(*os.File) error { return errors.New("sync failed") }); err != nil {
		t.Fatal("an already published database was reported as uncommitted:", err)
	}
	raw, err := os.ReadFile(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	var persisted Database
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted.Passwords["test"] == nil ||
		persisted.Passwords["test"].Label != "new" {
		t.Fatalf("published database differs after dir sync error: %v", err)
	}
}

func TestExpiryDisconnectsOpenWorkers(t *testing.T) {
	oldDB, oldPath := db, dbFile
	t.Cleanup(func() { db, dbFile = oldDB, oldPath })
	dbFile = filepath.Join(t.TempDir(), "passwords.json")
	const password = "test-expiry"
	db = &Database{Passwords: map[string]*PasswordEntry{password: {ExpiresAt: time.Now().Unix()}}}
	server, client := net.Pipe()
	defer client.Close()
	defer server.Close()
	defer trackCredentialConnection(password, "test-expiry-device", server)()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		expiredPasswordJanitor(ctx, 10*time.Millisecond)
	}()
	defer func() { cancel(); <-done }()
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("expected the expired session to close, got %v", err)
	}
}
