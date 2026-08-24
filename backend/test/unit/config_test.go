package unit

import (
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"flowtrade/internal/config"
)

// TestConfigSubprocessHelper is not a real test on its own -- it's invoked
// as a subprocess by the "process" tests below (the standard Go pattern
// for testing code paths that call os.Exit, since LoadConfig legitimately
// calls zap.L().Fatal(), which calls os.Exit(1), on invalid production
// config -- something that cannot be safely called in-process without
// killing the whole test binary).
//
// Controlled by env vars so the outer tests can drive many scenarios
// through one subprocess entry point:
//
//	RF_TEST_SCENARIO=missing_jwt_secret_prod
//	RF_TEST_SCENARIO=short_jwt_secret_prod
//	RF_TEST_SCENARIO=missing_database_url_prod
//	RF_TEST_SCENARIO=valid_prod
func TestConfigSubprocessHelper(t *testing.T) {
	if os.Getenv("RF_TEST_SCENARIO") == "" {
		t.Skip("only runs as a subprocess helper, see the Test*Process functions below")
	}
	config.LoadConfig()

	// dump_string_fields (see TestLoadConfig_EveryStringFieldReadsItsOwnEnvVar
	// below) needs the actual post-LoadConfig value of every string-typed
	// Config field, not just "did it survive" -- printed as one FIELD: line
	// per field so the parent process can compare each against the sentinel
	// it set, proving the env var actually reached that specific field
	// rather than just that LoadConfig didn't crash.
	if os.Getenv("RF_TEST_SCENARIO") == "dump_string_fields" {
		v := reflect.ValueOf(config.AppConfig)
		t2 := v.Type()
		for i := 0; i < t2.NumField(); i++ {
			if v.Field(i).Kind() == reflect.String {
				fmt.Printf("FIELD:%s=%s\n", t2.Field(i).Name, v.Field(i).String())
			}
		}
	}

	// If we reach this line, LoadConfig did not call os.Exit -- print a
	// sentinel the parent process can look for, then exit 0 explicitly so
	// the parent can tell "ran to completion" apart from "crashed".
	fmt.Println("RF_LOADCONFIG_SURVIVED")
	os.Exit(0)
}

// runConfigScenario re-execs this test binary with only
// TestConfigSubprocessHelper selected, in a clean environment containing
// only what the scenario explicitly sets -- this is what makes the
// production-vs-development, missing-vs-present assertions meaningful (no
// leftover environment variables from the host running the tests).
func runConfigScenario(t *testing.T, env map[string]string) (exitCode int, stdout string) {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^TestConfigSubprocessHelper$", "-test.v")
	cmd.Dir = t.TempDir() // no .env file from the real repo should be picked up
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}

	out, err := cmd.CombinedOutput()
	stdout = string(out)

	if err == nil {
		return 0, stdout
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode(), stdout
	}
	t.Fatalf("failed to run subprocess: %v\noutput:\n%s", err, stdout)
	return -1, stdout
}

func TestLoadConfigProduction_MissingJWTSecret_ExitsNonZero(t *testing.T) {
	code, _ := runConfigScenario(t, map[string]string{
		"RF_TEST_SCENARIO": "missing_jwt_secret_prod",
		"ENVIRONMENT":      "production",
		"DATABASE_URL":     "postgres://user:pass@db:5432/flowtrade",
		// JWT_SECRET deliberately absent.
	})
	if code == 0 {
		t.Fatal("LoadConfig must exit non-zero in production when JWT_SECRET is unset -- it must never silently fall back to a default")
	}
}

func TestLoadConfigProduction_ShortJWTSecret_ExitsNonZero(t *testing.T) {
	code, _ := runConfigScenario(t, map[string]string{
		"RF_TEST_SCENARIO": "short_jwt_secret_prod",
		"ENVIRONMENT":      "production",
		"DATABASE_URL":     "postgres://user:pass@db:5432/flowtrade",
		"JWT_SECRET":       "too-short",
	})
	if code == 0 {
		t.Fatal("LoadConfig must exit non-zero in production when JWT_SECRET is shorter than the minimum length")
	}
}

func TestLoadConfigProduction_MissingDatabaseURL_ExitsNonZero(t *testing.T) {
	code, _ := runConfigScenario(t, map[string]string{
		"RF_TEST_SCENARIO": "missing_database_url_prod",
		"ENVIRONMENT":      "production",
		"JWT_SECRET":       "a-perfectly-fine-32-plus-character-secret-value",
		// DATABASE_URL deliberately absent.
	})
	if code == 0 {
		t.Fatal("LoadConfig must exit non-zero in production when DATABASE_URL is unset")
	}
}

func TestLoadConfigProduction_ValidConfig_Survives(t *testing.T) {
	code, stdout := runConfigScenario(t, map[string]string{
		"RF_TEST_SCENARIO": "valid_prod",
		"ENVIRONMENT":      "production",
		"JWT_SECRET":       "a-perfectly-fine-32-plus-character-secret-value",
		"DATABASE_URL":     "postgres://user:pass@db:5432/flowtrade",
	})
	if code != 0 {
		t.Fatalf("LoadConfig should succeed with a valid production config, got exit code %d, output:\n%s", code, stdout)
	}
}

func TestLoadConfigProduction_MotilalWithoutClientIdentity_ExitsNonZero(t *testing.T) {
	code, _ := runConfigScenario(t, map[string]string{
		"RF_TEST_SCENARIO":    "motilal_prod_missing_client_identity",
		"ENVIRONMENT":         "production",
		"JWT_SECRET":          "a-perfectly-fine-32-plus-character-secret-value",
		"DATABASE_URL":        "postgres://user:pass@db:5432/flowtrade",
		"MOTILAL_APP_KEY":     "some-app-key",
		"MOTILAL_APP_SECRET":  "some-app-secret",
		"MOTILAL_ENVIRONMENT": "production",
		// MO_CLIENT_IP / MO_CLIENT_DEVICE_ID deliberately absent.
	})
	if code == 0 {
		t.Fatal("LoadConfig must exit non-zero when MOTILAL_ENVIRONMENT=production and MO_CLIENT_IP/MO_CLIENT_DEVICE_ID are unset -- " +
			"it must never silently send a fake client identity to a real-money exchange connection")
	}
}

func TestLoadConfigProduction_MotilalWithClientIdentity_Survives(t *testing.T) {
	code, stdout := runConfigScenario(t, map[string]string{
		"RF_TEST_SCENARIO":    "motilal_prod_with_client_identity",
		"ENVIRONMENT":         "production",
		"JWT_SECRET":          "a-perfectly-fine-32-plus-character-secret-value",
		"DATABASE_URL":        "postgres://user:pass@db:5432/flowtrade",
		"MOTILAL_APP_KEY":     "some-app-key",
		"MOTILAL_APP_SECRET":  "some-app-secret",
		"MOTILAL_ENVIRONMENT": "production",
		"MO_CLIENT_IP":        "203.0.113.10",
		"MO_CLIENT_DEVICE_ID": "flowtrade-prod-1",
	})
	if code != 0 {
		t.Fatalf("LoadConfig should survive in production with MO_CLIENT_IP/MO_CLIENT_DEVICE_ID set, got exit code %d, output:\n%s", code, stdout)
	}
}

// TestLoadConfig_EveryStringFieldReadsItsOwnEnvVar is the regression test
// for FT-01/W2-01: it reproduces the exact failure that let
// PERSONA_API_KEY and every RAZORPAY_* env var silently unmarshal as ""
// even with the real value set, in the exact environment shape production
// actually has (real env vars, no .env file -- see runConfigScenario's
// t.TempDir() working directory).
//
// Every string-typed Config field gets its own distinct sentinel value on
// its mapstructure-tagged env var name, with no .env file present, and the
// subprocess (dump_string_fields, see TestConfigSubprocessHelper) reports
// back what LoadConfig actually put in AppConfig for each one. A field
// whose env var was never bound comes back "" instead of its sentinel --
// which is exactly, silently, what happened to Persona/Razorpay before
// bindAllConfigEnvVars replaced the hand-maintained BindEnv list with a
// reflection walk over the struct. Because this test also walks the struct
// by reflection rather than naming fields, a NEW string field added later
// is automatically covered -- there is no list here to fall behind again.
//
// Sentinels are deliberately lowercase, trimmed, non-empty, and don't end
// in "/": several fields get light post-processing when unmarshaled as ""
// (MotilalEnvironment, CashfreeEnvironment, DatabaseURL, JWTSecret,
// SMTPFrom default from SMTPUsername, PublicAppURL derived from
// CORSAllowedOrigins) or unconditionally (PublicAppURL's TrimRight("/"),
// EarlyAccessOwnerEmail's ToLower+TrimSpace) -- a non-empty, already-clean
// sentinel passes through every one of those untouched, so this test
// asserts the env-binding plumbing specifically, not LoadConfig's other
// documented normalization behavior (which the scenario tests above
// already cover). Environment itself is swept the same way as every other
// field; its sentinel is never "production" (case-insensitively), which
// keeps every production-only Fatal() check in LoadConfig from firing here
// -- those are exercised by the dedicated production scenarios above.
func TestLoadConfigProduction_DBMaxOpenConnsExceedsPoolCeiling_ExitsNonZero(t *testing.T) {
	code, _ := runConfigScenario(t, map[string]string{
		"RF_TEST_SCENARIO":  "db_pool_ceiling_exceeded",
		"ENVIRONMENT":       "production",
		"JWT_SECRET":        "a-perfectly-fine-32-plus-character-secret-value",
		"DATABASE_URL":      "postgres://user:pass@db:5432/flowtrade",
		"DB_MAX_OPEN_CONNS": "20",
	})
	if code == 0 {
		t.Fatal("LoadConfig must exit non-zero in production when DB_MAX_OPEN_CONNS alone exceeds the entire shared pool ceiling -- one replica has no business claiming the whole budget")
	}
}

func TestLoadConfigProduction_DBMaxOpenConnsWithinCeiling_Survives(t *testing.T) {
	code, stdout := runConfigScenario(t, map[string]string{
		"RF_TEST_SCENARIO":  "db_pool_ceiling_ok",
		"ENVIRONMENT":       "production",
		"JWT_SECRET":        "a-perfectly-fine-32-plus-character-secret-value",
		"DATABASE_URL":      "postgres://user:pass@db:5432/flowtrade",
		"DB_MAX_OPEN_CONNS": "6",
	})
	if code != 0 {
		t.Fatalf("LoadConfig should survive in production with DB_MAX_OPEN_CONNS well under the pool ceiling, got exit code %d, output:\n%s", code, stdout)
	}
}

func TestLoadConfig_EveryStringFieldReadsItsOwnEnvVar(t *testing.T) {
	cfgType := reflect.TypeOf(config.Config{})
	env := map[string]string{"RF_TEST_SCENARIO": "dump_string_fields"}
	sentinels := map[string]string{} // Config field name -> expected value
	for i := 0; i < cfgType.NumField(); i++ {
		f := cfgType.Field(i)
		if f.Type.Kind() != reflect.String {
			continue
		}
		envKey := f.Tag.Get("mapstructure")
		if envKey == "" {
			t.Fatalf("Config field %s has no mapstructure tag -- add one so LoadConfig can bind it", f.Name)
		}
		sentinel := "sentinel-" + strings.ToLower(f.Name) + "-value"
		env[envKey] = sentinel
		sentinels[f.Name] = sentinel
	}
	if len(sentinels) == 0 {
		t.Fatal("found no string fields on config.Config -- reflection is broken, or the struct changed shape")
	}

	code, stdout := runConfigScenario(t, env)
	if code != 0 {
		t.Fatalf("subprocess exited %d with every field set to a harmless sentinel and no .env file -- output:\n%s", code, stdout)
	}
	if !strings.Contains(stdout, "RF_LOADCONFIG_SURVIVED") {
		t.Fatalf("subprocess did not report survival -- output:\n%s", stdout)
	}

	got := map[string]string{}
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSuffix(line, "\r")
		rest, ok := strings.CutPrefix(line, "FIELD:")
		if !ok {
			continue
		}
		name, value, ok := strings.Cut(rest, "=")
		if !ok {
			continue
		}
		got[name] = value
	}

	for name, want := range sentinels {
		have, reported := got[name]
		if !reported {
			t.Errorf("Config.%s: subprocess never reported this field -- dump_string_fields and this test's reflection walk have drifted apart", name)
			continue
		}
		if have != want {
			t.Errorf("Config.%s: env var was set to %q but AppConfig.%s came back %q -- its env var is not bound", name, want, name, have)
		}
	}
}

func TestLoadConfigDevelopment_MissingSecrets_SurvivesWithDefaults(t *testing.T) {
	code, stdout := runConfigScenario(t, map[string]string{
		"RF_TEST_SCENARIO": "dev_defaults",
		"ENVIRONMENT":      "development",
		// Both JWT_SECRET and DATABASE_URL deliberately absent -- development
		// mode should fill in clearly-labeled insecure defaults and continue.
	})
	if code != 0 {
		t.Fatalf("LoadConfig should not exit in development even with no secrets configured, got exit code %d, output:\n%s", code, stdout)
	}
}
