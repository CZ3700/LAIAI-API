package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/objectstore"
)

const (
	v1StorageSettingsKey  = "storage_settings"
	maxSettingsImageBytes = 5 << 20
	maxSettingsBodyBytes  = 6 << 20
)

func (s *Server) decryptStorageSecret(val string) string {
	val = strings.TrimSpace(val)
	if val == "" {
		return ""
	}
	if s.keyring != nil && strings.HasPrefix(val, "enc:v1:") {
		dec, err := s.keyring.Decrypt(val)
		if err != nil {
			s.Log().Warn("decrypt storage secret failed", "err", err)
			return ""
		}
		return strings.TrimSpace(dec)
	}
	return val
}

func (s *Server) encryptStorageSecret(val string) (string, error) {
	val = strings.TrimSpace(val)
	if val == "" {
		return "", nil
	}
	if strings.HasPrefix(val, "enc:v1:") || s.keyring == nil {
		return val, nil
	}
	enc, err := s.keyring.Encrypt(val)
	if err != nil {
		return "", fmt.Errorf("encrypt storage secret: %w", err)
	}
	return enc, nil
}

func (s *Server) loadSystemStorageSettings() objectstore.StorageSettings {
	var cfg objectstore.StorageSettings
	raw := strings.TrimSpace(s.getSetting(v1StorageSettingsKey))
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	} else if fullRaw := strings.TrimSpace(s.getSetting(v1FullSettingsKey)); fullRaw != "" {
		var full map[string]json.RawMessage
		if json.Unmarshal([]byte(fullRaw), &full) == nil {
			if stRaw, ok := full["storage"]; ok {
				_ = json.Unmarshal(stRaw, &cfg)
			}
		}
	}
	cfg.TOSSecretKey = s.decryptStorageSecret(cfg.TOSSecretKey)
	cfg.COSSecretKey = s.decryptStorageSecret(cfg.COSSecretKey)
	return cfg
}

func (s *Server) loadSystemObjectStore() (*objectstore.ObjectStore, bool) {
	store, ok := objectstore.FromSettings(s.loadSystemStorageSettings())
	if !ok {
		return nil, false
	}
	if s.storageHTTPClient != nil {
		store.SetHTTPClient(s.storageHTTPClient)
	}
	return store, true
}

func (s *Server) v1SettingsStorageTest(c *gin.Context) {
	var req struct {
		Provider string `json:"provider"`
		objectstore.StorageSettings
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid storage test payload")
		return
	}
	saved := s.loadSystemStorageSettings()
	cfg := req.StorageSettings
	if strings.TrimSpace(cfg.TOSAccessKey) == "" {
		cfg.TOSAccessKey = saved.TOSAccessKey
	}
	if objectstore.IsMaskedSecret(cfg.TOSSecretKey) {
		cfg.TOSSecretKey = saved.TOSSecretKey
	}
	if strings.TrimSpace(cfg.COSSecretID) == "" {
		cfg.COSSecretID = saved.COSSecretID
	}
	if objectstore.IsMaskedSecret(cfg.COSSecretKey) {
		cfg.COSSecretKey = saved.COSSecretKey
	}
	provider := strings.TrimSpace(req.Provider)
	if provider == "" {
		provider = cfg.DefaultProvider
	}
	store, ok := objectstore.FromSettingsFor(cfg, objectstore.ParseStoreKind(provider))
	if !ok {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "请先填写该存储的完整凭证（密钥、地域、Endpoint、Bucket）",
		})
		return
	}
	if s.storageHTTPClient != nil {
		store.SetHTTPClient(s.storageHTTPClient)
	}
	msg, err := store.TestConnection(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "测试失败: " + err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": msg,
	})
}

func (s *Server) v1SettingsStorageBuckets(c *gin.Context) {
	var req objectstore.ListBucketsQuery
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid bucket list payload")
		return
	}
	saved := s.loadSystemStorageSettings()
	buckets, err := objectstore.ListBucketsAuto(
		c.Request.Context(),
		s.storageHTTPClient,
		req,
		saved.TOSAccessKey,
		saved.TOSSecretKey,
		saved.COSSecretID,
		saved.COSSecretKey,
	)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"buckets": buckets,
	})
}

func (s *Server) storageNotEnabledMessage(action string) string {
	cfg := s.loadSystemStorageSettings()
	provider := strings.TrimSpace(cfg.DefaultProvider)
	if provider == "" || strings.EqualFold(provider, "none") {
		_, tosReady := objectstore.FromSettingsFor(cfg, objectstore.KindTOS)
		_, cosReady := objectstore.FromSettingsFor(cfg, objectstore.KindCOS)
		if tosReady || cosReady {
			return action + "失败：已配置对象存储凭证但尚未启用，请在「存储设置 → 对象存储设置」中点击对应厂商卡片的「设为默认」并保存"
		}
		return action + "需要先在「存储设置 → 对象存储设置」中配置并启用对象存储"
	}
	return action + "失败：当前默认对象存储配置不完整，请在「存储设置 → 对象存储设置」中补全凭证、地域、Endpoint 与 Bucket"
}

func (s *Server) v1SettingsUploadImage(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxSettingsBodyBytes)
	store, ok := s.loadSystemObjectStore()
	if !ok {
		_, _ = io.Copy(io.Discard, c.Request.Body)
		fail(c, http.StatusBadRequest, s.storageNotEnabledMessage("上传图片"))
		return
	}
	if err := c.Request.ParseMultipartForm(maxSettingsBodyBytes); err != nil {
		fail(c, http.StatusBadRequest, "读取上传内容失败，请确认图片大小不超过 5MB")
		return
	}
	slot := objectstore.SanitizeToken(strings.TrimSpace(c.PostForm("slot")), "image", 32)
	fh, err := c.FormFile("file")
	if err != nil {
		fail(c, http.StatusBadRequest, "请选择要上传的图片")
		return
	}
	if fh.Size > maxSettingsImageBytes {
		fail(c, http.StatusBadRequest, "图片大小不能超过 5MB")
		return
	}
	f, err := fh.Open()
	if err != nil {
		fail(c, http.StatusBadRequest, "读取文件失败")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSettingsImageBytes+1))
	if err != nil {
		fail(c, http.StatusBadRequest, "读取文件失败")
		return
	}
	if len(data) > maxSettingsImageBytes {
		fail(c, http.StatusBadRequest, "图片大小不能超过 5MB")
		return
	}
	mime := strings.ToLower(strings.TrimSpace(fh.Header.Get("Content-Type")))
	if semi, _, found := strings.Cut(mime, ";"); found {
		mime = strings.TrimSpace(semi)
	}
	if !strings.HasPrefix(mime, "image/") {
		detected := strings.ToLower(http.DetectContentType(data))
		if strings.HasPrefix(detected, "image/") {
			mime = detected
		} else {
			fail(c, http.StatusBadRequest, "只支持上传图片格式的文件")
			return
		}
	}
	ext := objectstore.UploadExt(fh.Filename, "png")
	objectKey := store.SiteKey(
		objectstore.SiteFolderSettings,
		fmt.Sprintf("%s_%d.%s", slot, s.now().UnixMilli(), ext),
	)
	fileURL, err := store.UploadFile(c.Request.Context(), objectKey, data, mime, "")
	if err != nil {
		s.Log().Warn("settings image upload failed", "object_key", objectKey, "err", err)
		fail(c, http.StatusInternalServerError, "图片上传失败，请稍后重试")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"file_url":   fileURL,
		"object_key": objectKey,
	})
}
