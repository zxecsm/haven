package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type taskListResponse struct {
	Items  []taskView `json:"items"`
	Active int        `json:"active"`
}

type taskRemovedResponse struct {
	Removed int `json:"removed"`
}

func taskParseIDParam(c *gin.Context) (string, error) {
	value := c.Param("id")
	if !id.IsUlid(value) {
		return "", fieldError("", "任务 ID 不正确")
	}
	return value, nil
}

func (s *serverState) registerTaskRoutes(api *gin.RouterGroup) {
	s.initTaskManager()
	tasks := api.Group("/tasks", s.session.requireAuth())

	tasks.GET("", s.handleTaskList)
	tasks.DELETE("/finished", s.handleTaskClearFinished)
	tasks.GET("/:id", s.handleTaskGet)
	tasks.POST("/:id/cancel", s.handleTaskCancel)
	tasks.DELETE("/:id", s.handleTaskRemove)
}

func (s *serverState) handleTaskList(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	items := s.listTasks(user.ID)
	active := 0
	for _, item := range items {
		if item.Status == taskStatusQueued || item.Status == taskStatusRunning {
			active++
		}
	}
	c.JSON(http.StatusOK, taskListResponse{Items: items, Active: active})
}

func (s *serverState) handleTaskClearFinished(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	c.JSON(http.StatusOK, taskRemovedResponse{Removed: s.clearFinishedTasks(user.ID)})
}

func (s *serverState) handleTaskGet(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	taskID, err := taskParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	detail := s.getTaskDetail(user.ID, taskID)
	if detail == nil {
		abortWithError(c, apperr.NotFound("任务不存在或已过期"))
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (s *serverState) handleTaskCancel(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	taskID, err := taskParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	view := s.cancelTask(user.ID, taskID)
	if view == nil {
		abortWithError(c, apperr.NotFound("任务不存在或已结束"))
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *serverState) handleTaskRemove(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	taskID, err := taskParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !s.removeTask(user.ID, taskID) {
		abortWithError(c, apperr.NotFound("任务不存在或仍在运行"))
		return
	}
	c.Status(http.StatusNoContent)
}
