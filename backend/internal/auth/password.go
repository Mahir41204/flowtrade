package auth

import (
	"flowtrade/internal/config"

	"golang.org/x/crypto/bcrypt"
)

// defaultBcryptCost is used whenever config.AppConfig.BcryptCost is unset
// (zero) -- covers every production path (config.LoadConfig sets it to 12
// via viper's own default) and any test binary that never touches
// AppConfig.BcryptCost at all, so this can never silently weaken outside a
// test helper that explicitly opts in to a faster cost.
const defaultBcryptCost = 12

func HashPassword(password string) (string, error) {
	cost := config.AppConfig.BcryptCost
	if cost <= 0 {
		cost = defaultBcryptCost
	}
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	return string(bytes), err
}

func CheckPassword(password, hash string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	return err == nil
}
