package handler

import (
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// LeaderboardHandler serves the user-facing leaderboards and the caller's season level.
// A disabled feature answers enabled=false with no data rather than an error.
type LeaderboardHandler struct {
	leaderboard *service.LeaderboardService
}

func NewLeaderboardHandler(leaderboard *service.LeaderboardService) *LeaderboardHandler {
	return &LeaderboardHandler{leaderboard: leaderboard}
}

// Board GET /api/v1/leaderboard?board=invites&period=week|month|all&offset=0|1
func (h *LeaderboardHandler) Board(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
	if err != nil {
		response.BadRequest(c, "invalid offset")
		return
	}
	view, err := h.leaderboard.Board(c.Request.Context(), c.DefaultQuery("board", service.LeaderboardBoardInvites), c.DefaultQuery("period", service.LeaderboardPeriodWeek), offset, subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

// Season GET /api/v1/leaderboard/season
func (h *LeaderboardHandler) Season(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	view, err := h.leaderboard.Season(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}
