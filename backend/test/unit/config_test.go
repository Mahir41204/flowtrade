package unit

import (
	"fmt"
	"os"
	"os/exec"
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
