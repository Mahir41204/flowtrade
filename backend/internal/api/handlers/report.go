package handlers

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type ReportHandler struct{}

// GetReportPreferences returns the caller's preferences, creating the
// product-default row (weekly + monthly on, daily off -- see the
// gorm default tags on models.ReportPreference) on first access. Mirrors
// AlertPreferencesHandler.GetAlertPreferences; unlike alert preferences
// (default everything off), the scheduler itself also applies these same
// defaults to users who've never called this endpoint at all (see
// report.loadPreference) -- creating the row here just makes it visible
// and editable in Settings, not the mechanism the default depends on.
func (h *ReportHandler) GetReportPreferences(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var pref models.ReportPreference
	if err := database.DB.Where("user_id = ?", userID).First(&pref).Error; err != nil {
		pref = models.ReportPreference{UserID: userID.(uuid.UUID)}
		if err := database.DB.Create(&pref).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load report preferences"})
			return
		}
	}
	c.JSON(http.StatusOK, pref)
}

type UpdateReportPreferencesRequest struct {
	DailyEnabled   bool `json:"daily_enabled"`
	WeeklyEnabled  bool `json:"weekly_enabled"`
	MonthlyEnabled bool `json:"monthly_enabled"`
}

func (h *ReportHandler) UpdateReportPreferences(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req UpdateReportPreferencesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var pref models.ReportPreference
	if err := database.DB.Where("user_id = ?", userID).First(&pref).Error; err != nil {
		pref = models.ReportPreference{UserID: userID.(uuid.UUID)}
	}
	pref.DailyEnabled = req.DailyEnabled
	pref.WeeklyEnabled = req.WeeklyEnabled
	pref.MonthlyEnabled = req.MonthlyEnabled

	if err := database.DB.Save(&pref).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save report preferences"})
		return
	}
	c.JSON(http.StatusOK, pref)
}

// ListReports returns metadata (not the file bytes -- see DownloadReport)
// for every report generated for this user, most recent first.
func (h *ReportHandler) ListReports(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var files []models.ReportFile
	if err := database.DB.Where("user_id = ?", userID).
		Order("created_at desc").Limit(100).Find(&files).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list reports"})
		return
	}
	c.JSON(http.StatusOK, files)
}

// DownloadReport streams a previously generated report's bytes. Authorized
// by UserID match on the file row itself, not via any notification --
// see models.ReportFile's doc comment.
func (h *ReportHandler) DownloadReport(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var file models.ReportFile
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&file).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "report not found"})
		return
	}

	c.Header("Content-Disposition", `attachment; filename="`+file.Filename+`"`)
	c.Data(http.StatusOK, file.ContentType, file.Data)
}
