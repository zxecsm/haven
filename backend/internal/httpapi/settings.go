package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
)

type allowRegisterResponse struct {
	AllowRegister bool `json:"allowRegister"`
}

func (s *serverState) requireSettingsAdmin(c *gin.Context) (*PublicUser, bool) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return nil, false
	}
	if !isAdminUser(user) {
		abortWithError(c, apperr.Forbidden("只有管理员可以修改系统设置"))
		return nil, false
	}
	return user, true
}

func (s *serverState) handleGetSystemSettings(c *gin.Context) {
	if _, ok := s.requireSettingsAdmin(c); !ok {
		return
	}
	c.JSON(http.StatusOK, allowRegisterResponse{AllowRegister: s.config.Get().AllowRegister})
}

func (s *serverState) handlePatchSystemSettings(c *gin.Context) {
	user, ok := s.requireSettingsAdmin(c)
	if !ok {
		return
	}
	input, err := parseSettingsInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if input.AllowRegister != nil && !isSuperadminUser(user) {
		abortWithError(c, apperr.Forbidden("只有超级管理员可以修改注册开关"))
		return
	}
	saved, err := s.config.Update(func(cfg *config.FileConfig) error {
		if input.AllowRegister != nil {
			cfg.AllowRegister = *input.AllowRegister
		}
		return nil
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	if input.AllowRegister != nil {
		s.logger.Warn("管理员更新系统配置",
			zap.String("adminId", user.ID),
			zap.Strings("fields", []string{"allowRegister"}),
		)
	}
	c.JSON(http.StatusOK, allowRegisterResponse{AllowRegister: saved.AllowRegister})
}
