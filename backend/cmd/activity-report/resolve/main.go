// Companion to cmd/activity-report: resolves a handful of user IDs to their
// emails and admin-role status. Read-only.
package main

import (
	"flag"
	"fmt"
	"strings"

	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

func main() {
	idsFlag := flag.String("ids", "", "comma-separated user UUIDs")
	flag.Parse()

	logger, _ := zap.NewProduction()
	zap.ReplaceGlobals(logger)
	config.LoadConfig()
	database.Connect()

	for _, raw := range strings.Split(*idsFlag, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		id, err := uuid.Parse(raw)
		if err != nil {
			fmt.Println(raw, "-- invalid uuid")
			continue
		}
		var u models.User
		if err := database.DB.First(&u, "id = ?", id).Error; err != nil {
			fmt.Println(raw, "-- not found")
			continue
		}
		var roles []string
		database.DB.Model(&models.UserRole{}).Where("user_id = ?", id).Pluck("role", &roles)
		verified := "not verified"
		if u.EmailVerifiedAt != nil {
			verified = "verified " + u.EmailVerifiedAt.Format("2006-01-02")
		}
		fmt.Printf("%s -- %s -- roles=%v -- registered %s -- %s\n",
			raw, u.Email, roles, u.CreatedAt.Format("2006-01-02 15:04"), verified)
	}
}
