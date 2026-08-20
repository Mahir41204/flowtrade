package featureflags

import (
	"errors"
	"testing"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// requireTestDB connects to TEST_DATABASE_URL and points database.DB at it.
// Deliberately not test/testutil (see report_test.go's/backtest's
// scheduler_test.go identical helper for why an internal test file --
// package featureflags, not featureflags_test -- has to stay clear of
// anything that could import featureflags back).
func requireTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.RequireDB(t, "featureflags")
	database.DB = db
	return db
}

// invalidateCache forces the next Enabled() call to hit the DB -- tests use
// this instead of waiting out cacheTTL, since the cache is a process-wide
// package var that TRUNCATE/isolated-schema-per-test-binary doesn't touch.
func invalidateCache() {
	mu.Lock()
	cachedAt = time.Time{}
	mu.Unlock()
}

func TestEnabledDefaultsFalseForUnknownKey(t *testing.T) {
	requireTestDB(t)
	if Enabled("this.key.was.never.defined") {
		t.Error("Enabled() = true for a key nobody ever registered, want false (fail closed)")
	}
}

func TestEnsureDefinedThenEnabledDefaultsFalse(t *testing.T) {
	db := requireTestDB(t)
	key := "test." + uuid.NewString()
	if err := EnsureDefined(key, "a test flag"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	invalidateCache()

	if Enabled(key) {
		t.Error("Enabled() = true immediately after EnsureDefined, want false (the documented default)")
	}
	_ = db
}

func TestSetEnabledTogglesAndInvalidatesCacheImmediately(t *testing.T) {
	requireTestDB(t)
	key := "test." + uuid.NewString()
	if err := EnsureDefined(key, "a test flag"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	invalidateCache()

	// Prime the cache at false, then flip -- Enabled() must reflect the
	// change on the very next call, not wait out cacheTTL.
	if Enabled(key) {
		t.Fatal("precondition failed: flag already enabled")
	}
	if err := SetEnabled(key, true, uuid.New()); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	if !Enabled(key) {
		t.Error("Enabled() = false immediately after SetEnabled(true), want true -- cache was not invalidated")
	}

	if err := SetEnabled(key, false, uuid.New()); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	if Enabled(key) {
		t.Error("Enabled() = true immediately after SetEnabled(false), want false")
	}
}

func TestEnsureDefinedNeverOverwritesExistingEnabledState(t *testing.T) {
	requireTestDB(t)
	key := "test." + uuid.NewString()
	if err := EnsureDefined(key, "original description"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	if err := SetEnabled(key, true, uuid.New()); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}

	// Simulates a redeploy re-running EnsureDefined for every known flag at
	// boot -- an admin's prior choice must survive that.
	if err := EnsureDefined(key, "original description"); err != nil {
		t.Fatalf("second EnsureDefined: %v", err)
	}
	invalidateCache()

	if !Enabled(key) {
		t.Error("a second EnsureDefined call reset an already-enabled flag back to disabled")
	}
}

func TestSetEnabledUnknownKeyReturnsNotFound(t *testing.T) {
	requireTestDB(t)
	err := SetEnabled("test.does.not.exist."+uuid.NewString(), true, uuid.New())
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("SetEnabled on an undefined key: err = %v, want gorm.ErrRecordNotFound", err)
	}
}

func TestListReturnsAlphabeticalByKey(t *testing.T) {
	db := requireTestDB(t)
	db.Exec("TRUNCATE TABLE feature_flags")

	keys := []string{"test.c." + uuid.NewString(), "test.a." + uuid.NewString(), "test.b." + uuid.NewString()}
	for _, k := range keys {
		if err := EnsureDefined(k, "test"); err != nil {
			t.Fatalf("EnsureDefined(%q): %v", k, err)
		}
	}

	flags, err := List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(flags) != 3 {
		t.Fatalf("len(List()) = %d, want 3", len(flags))
	}
	for i := 1; i < len(flags); i++ {
		if flags[i-1].Key > flags[i].Key {
			t.Errorf("List() not sorted ascending by key: %q came before %q", flags[i-1].Key, flags[i].Key)
		}
	}
}
