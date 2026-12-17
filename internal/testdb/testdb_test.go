package testdb

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestUniqueDBName(t *testing.T) {
	t.Parallel()

	longName := "TestVeryLongPackageAndSubtestName/With_Special-Chars/" + strings.Repeat("a", 80)
	name1 := uniqueDBName(longName)
	name2 := uniqueDBName(longName)

	if len(name1) > maxIdentLen {
		t.Fatalf("expected identifier length <= %d, got %d (%q)", maxIdentLen, len(name1), name1)
	}
	if name1 == name2 {
		t.Fatalf("expected unique database names, got identical %q", name1)
	}
	if !strings.HasPrefix(name1, "tf_") {
		t.Fatalf("expected tf_ prefix, got %q", name1)
	}
}

func TestSanitizeIdentifier(t *testing.T) {
	t.Parallel()

	got := sanitizeIdentifier("TestLogin/Wrong_Password-123!!")
	want := "testlogin_wrong_password_123"
	if got != want {
		t.Fatalf("sanitizeIdentifier() = %q, want %q", got, want)
	}
}

func TestIsObjectInUseError(t *testing.T) {
	t.Parallel()

	if !isObjectInUseError(&pgconn.PgError{Code: pgCodeObjInUse}) {
		t.Fatal("expected SQLSTATE 55006 to be detected")
	}
	if !isObjectInUseError(fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: pgCodeObjInUse})) {
		t.Fatal("expected wrapped SQLSTATE 55006 to be detected")
	}
	if isObjectInUseError(&pgconn.PgError{Code: "23505"}) {
		t.Fatal("did not expect SQLSTATE 23505 to be treated as 55006")
	}
	if isObjectInUseError(errors.New("plain error")) {
		t.Fatal("did not expect plain error to be treated as 55006")
	}
}

func TestShortModeSkips(t *testing.T) {
	if !testing.Short() {
		t.Skip("only runs in -short mode")
	}

	t.Run("New", func(t *testing.T) {
		t.Setenv("TEST_POSTGRES_TEMPLATE_DB", "")
		New(t)
		t.Fatal("expected New to skip in short mode")
	})

	t.Run("NewWithTemplate", func(t *testing.T) {
		NewWithTemplate(t, "")
		t.Fatal("expected NewWithTemplate to skip in short mode")
	})
}
