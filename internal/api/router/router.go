package router

import (
	"filecodebox/internal/api/download"
	"strings"
	"time"

	"filecodebox/internal/api/handler/admin"
	"filecodebox/internal/api/handler/chunk"
	"filecodebox/internal/api/handler/common"
	"filecodebox/internal/api/handler/delivery"
	"filecodebox/internal/api/handler/mcp"
	"filecodebox/internal/api/handler/presign"
	"filecodebox/internal/api/handler/share"
	"filecodebox/internal/api/middleware"
	"filecodebox/internal/api/urls"
	"filecodebox/internal/config"
	"filecodebox/internal/storage"
	"filecodebox/internal/storage/backend"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

// 在安装检查、鉴权和限流可能提前返回前，仅为 API 和管理路径禁用缓存。
func noStoreAPIAndAdmin(c *httpx.Context) {
	first, _, _ := strings.Cut(strings.TrimPrefix(urls.RelativePath(c), "/"), "/")
	if first == "api" || first == "admin" {
		c.Header("Cache-Control", "no-store")
	}
}

// SetupRouter 统一装配所有路由与中间件
func SetupRouter(
	engine *httpx.Engine,
	db *gorm.DB,
	cfgMgr *config.ConfigManager,
	driver storage.Driver,
	staticCfg *config.StaticConfig,
	startTime time.Time,
) error {
	basePath, err := config.NormalizeBasePath(staticCfg.Server.BasePath)
	if err != nil {
		return err
	}
	manager, err := backend.NewManager(db, cfgMgr, staticCfg, driver)
	if err != nil {
		return err
	}
	driver = manager
	localRoot := staticCfg.GetLocalRoot()

	// 全局安装向导拦截检查（未初始化时拦截 API 并导向 /setup）
	engine.Use(
		urls.Middleware(basePath),
		noStoreAPIAndAdmin,
		middleware.CORS,
		middleware.ClientIPMiddleware(cfgMgr),
		common.SetupGuardMiddleware(cfgMgr),
		download.Middleware(),
	)
	if basePath != "/" {
		engine.Any(strings.TrimSuffix(basePath, "/"), func(c *httpx.Context) {})
	}
	app := engine.Group(strings.TrimSuffix(basePath, "/"))

	// 公共与元数据端点
	configHandler := common.NewConfigHandler(cfgMgr)
	app.GET("/api/v1/config", configHandler.GetPublicConfig)
	app.POST("/", configHandler.GetLegacyConfig)
	app.GET("/robots.txt", configHandler.GetRobotsTxt)
	app.POST("/mcp", mcp.Handler(db, cfgMgr, driver))

	// 健康检查与存活探针
	engine.GET("/health", func(c *httpx.Context) {
		cfg := cfgMgr.Get()
		c.JSON(200, response.Envelope{
			Code:    200,
			Message: "ok",
			Detail: map[string]interface{}{
				"status":   "ok",
				"version":  common.AppVersion,
				"database": "sqlite",
				"storage":  cfg.FileStorage,
				"theme":    cfg.ThemesSelect,
			},
		})
	})
	app.GET("/ping", func(c *httpx.Context) {
		c.JSON(200, httpx.H{"message": "pong"})
	})

	uploadAuth := middleware.RequireUploadAuth(db, cfgMgr)
	uploadReplayAuth := middleware.UploadResultReplayAuth(db, cfgMgr)
	uploadLimit := middleware.LimitMiddleware("upload", cfgMgr)
	errorLimit := middleware.LimitMiddleware("error", cfgMgr)
	metadataLimit := middleware.LimitMiddleware("metadata", cfgMgr)
	deliveryHandler := delivery.NewHandler(db, cfgMgr)
	deliveryAuthLimit := middleware.RequestLimitMiddleware("delivery_auth", 30, time.Minute)
	deliveryRefreshLimit := middleware.RequestLimitMiddleware("delivery_refresh", 60, time.Minute)
	app.POST("/api/ext/delivery/authorize", delivery.NoStore, deliveryAuthLimit, deliveryHandler.Authorize)
	app.POST("/api/ext/delivery/refresh", delivery.NoStore, deliveryRefreshLimit, deliveryHandler.Refresh)

	// 分享路由组
	textHandler := share.NewTextHandler(db, cfgMgr)
	fileHandler := share.NewFileHandler(db, cfgMgr, driver)
	selectHandler := share.NewSelectHandler(db, cfgMgr, driver, localRoot)
	downloadHandler := share.NewDownloadHandler(db, cfgMgr, driver, localRoot)
	claimInitLimit := middleware.RequestLimitMiddleware("claim_init", 30, time.Minute)
	claimReadLimit := middleware.RequestLimitMiddleware("claim_read", 600, time.Minute)
	claimStatusLimit := middleware.RequestLimitMiddleware("claim_status", 120, time.Minute)
	app.GET("/api/ext/pickups/status", metadataLimit, middleware.RequestLimitMiddleware("pickup_status", 60, time.Minute), selectHandler.PickupStatus)
	managementLimit := middleware.RequestLimitMiddleware("share_management", 60, time.Minute)
	app.GET("/api/ext/shares/current/events", managementLimit, selectHandler.Events)
	app.GET("/api/ext/shares/current", managementLimit, selectHandler.Manage)
	app.PATCH("/api/ext/shares/current", managementLimit, selectHandler.Adjust)
	app.DELETE("/api/ext/shares/current", managementLimit, selectHandler.Revoke)
	app.POST("/api/ext/claims", errorLimit, claimInitLimit, selectHandler.CreateClaim)
	app.GET("/api/ext/claims/current", claimStatusLimit, selectHandler.GetClaim)

	shareGroup := app.Group("/share")
	{
		// 文本与文件分享 (支持游客开关与 upload 限流)
		shareGroup.POST("/text/", uploadAuth, uploadLimit, textHandler.ShareText)
		shareGroup.POST("/file/", uploadAuth, uploadLimit, fileHandler.ShareFile)

		// 提取与详情
		shareGroup.POST("/select/", errorLimit, claimInitLimit, selectHandler.SelectFile)
		shareGroup.GET("/select/", errorLimit, claimReadLimit, selectHandler.GetCodeFile)
		shareGroup.HEAD("/select/", errorLimit, claimReadLimit, selectHandler.GetCodeFile)

		// 元数据查看 (不扣减下载次数)
		shareGroup.GET("/metadata/", metadataLimit, selectHandler.GetFileMetadata)
		shareGroup.POST("/metadata/", metadataLimit, selectHandler.GetFileMetadata)

		// 安全防盗链下载 (原子扣减计数与 Range 断点下载)
		shareGroup.GET("/download", errorLimit, claimReadLimit, downloadHandler.DownloadFile)
		shareGroup.HEAD("/download", errorLimit, claimReadLimit, downloadHandler.DownloadFile)
	}

	// 大文件分片上传路由组
	chunkInitHandler := chunk.NewChunkHandler(db, cfgMgr)
	chunkUploadHandler := chunk.NewUploadChunkHandler(db, cfgMgr, driver)
	chunkStatusHandler := chunk.NewStatusHandler(db, driver)
	chunkCompleteHandler := chunk.NewCompleteChunkHandler(db, cfgMgr, driver)

	chunkProtocol := middleware.UploadSessionProtocol(db, cfgMgr)
	chunkInitLimit := middleware.RequestLimitMiddleware("chunk_init", 30, time.Minute)
	chunkRequestLimit := middleware.RequestLimitMiddleware("chunk_request", 600, time.Minute)
	chunkStateLimit := middleware.RequestLimitMiddleware("chunk_state", 120, time.Minute)
	chunkGroup := app.Group("/chunk", middleware.LegacyUpload, chunkProtocol)
	app.GET("/api/ext/uploads/current", chunkProtocol, chunkStateLimit, chunkStatusHandler.GetCurrent)
	app.DELETE("/api/ext/uploads/current", chunkProtocol, chunkStateLimit, chunkStatusHandler.CancelCurrent)
	app.GET("/api/ext/text-uploads/current", chunkProtocol, chunkStateLimit, textHandler.GetCurrent)
	app.DELETE("/api/ext/text-uploads/current", chunkProtocol, chunkStateLimit, textHandler.CancelCurrent)
	{
		chunkGroup.POST("/upload/init/", uploadAuth, uploadLimit, chunkInitLimit, chunkInitHandler.InitChunkUpload)
		chunkGroup.POST("/upload/chunk/:upload_id/:chunk_index", uploadAuth, chunkRequestLimit, chunkUploadHandler.UploadChunk)
		chunkGroup.GET("/upload/status/:upload_id", chunkStateLimit, chunkStatusHandler.GetStatus)
		chunkGroup.DELETE("/upload/:upload_id", chunkStateLimit, chunkStatusHandler.CancelUpload)
		chunkGroup.POST("/upload/complete/:upload_id", uploadReplayAuth, chunkRequestLimit, chunkCompleteHandler.CompleteUpload)
	}

	collectionGroup := app.Group("/api/ext/collections", chunkProtocol)
	collectionGroup.POST("", uploadAuth, uploadLimit, chunkInitLimit, selectHandler.InitCollection)
	collectionGroup.GET("/current", chunkStateLimit, selectHandler.CurrentCollection)
	collectionGroup.DELETE("/current", chunkStateLimit, selectHandler.CancelCollection)
	collectionGroup.POST("/current/publish", uploadAuth, chunkRequestLimit, selectHandler.PublishCollection)
	app.GET("/api/ext/collections/select", metadataLimit, selectHandler.SelectCollection)
	app.GET("/api/ext/collections/zip", claimReadLimit, selectHandler.CollectionZip)
	app.GET("/api/ext/collections/manage/events", managementLimit, selectHandler.CollectionEvents)
	app.GET("/api/ext/collections/manage", managementLimit, selectHandler.ManageCollection)
	app.DELETE("/api/ext/collections/manage", managementLimit, selectHandler.RevokeCollection)

	// 预签名上传与代理转存路由组
	presignHandler := presign.NewPresignHandler(db, cfgMgr, driver)
	presignInitLimit := middleware.RequestLimitMiddleware("presign_init", 30, time.Minute)
	presignRequestLimit := middleware.RequestLimitMiddleware("presign_request", 120, time.Minute)
	presignStateLimit := middleware.RequestLimitMiddleware("presign_state", 120, time.Minute)

	app.GET("/api/ext/presign-uploads/current", chunkProtocol, presignStateLimit, presignHandler.GetCurrent)
	app.DELETE("/api/ext/presign-uploads/current", chunkProtocol, presignStateLimit, presignHandler.CancelCurrent)
	for _, prefix := range []string{"/presign", "/api/presign"} {
		presignGroup := app.Group(prefix, middleware.LegacyUpload, chunkProtocol)
		presignGroup.POST("/upload/init", uploadAuth, uploadLimit, presignInitLimit, presignHandler.InitUpload)
		presignGroup.PUT("/upload/proxy/:upload_id", uploadReplayAuth, presignRequestLimit, presignHandler.ProxyUpload)
		presignGroup.POST("/upload/confirm/:upload_id", uploadReplayAuth, presignRequestLimit, presignHandler.ConfirmUpload)
		presignGroup.GET("/upload/status/:upload_id", presignStateLimit, presignHandler.GetStatus)
		presignGroup.DELETE("/upload/:upload_id", presignStateLimit, presignHandler.CancelUpload)
	}

	// 后台管理路由组 (对齐 Python apps/admin/views.py)
	adminAuth := middleware.RequireAdminAuth(cfgMgr)
	deliveryAdmin := app.Group("/api/ext/admin/delivery-codes", delivery.NoStore, adminAuth)
	deliveryAdmin.GET("", deliveryHandler.List)
	deliveryAdmin.POST("", deliveryHandler.Create)
	deliveryAdmin.POST("/batch", deliveryHandler.CreateBatch)
	deliveryAdmin.POST("/batch/action", deliveryHandler.BatchAction)
	deliveryAdmin.PATCH("/:id", deliveryHandler.Update)
	deliveryAdmin.POST("/:id/action", deliveryHandler.Action)
	deliveryAdmin.POST("/:id/secret", deliveryHandler.Secret)
	loginLimit := middleware.LimitMiddleware("login", cfgMgr)

	authHandler := admin.NewAuthHandler(db, cfgMgr)
	if err := authHandler.ConfigurePasskeys(); err != nil {
		return err
	}
	keys := app.Group("/admin/passkeys", authHandler.PasskeyGuard)
	keys.GET("", adminAuth, authHandler.PasskeyList)
	keys.POST("/begin", loginLimit, middleware.RequestLimitMiddleware("passkey_begin", 45, time.Minute), authHandler.Begin)
	keys.POST("/finish", loginLimit, middleware.RequestLimitMiddleware("passkey_finish", 45, time.Minute), authHandler.Finish)
	dashboardHandler := admin.NewDashboardHandler(db, cfgMgr, startTime)
	adminConfigHandler := admin.NewConfigHandler(db, cfgMgr)
	localHandler := admin.NewLocalHandler(db, cfgMgr, localRoot)
	adminFileHandler := admin.NewFileHandler(db, cfgMgr, driver, localRoot)

	adminGroup := app.Group("/admin")
	{
		// 认证公开入口 (受 login 限流管控)
		adminGroup.POST("/login", loginLimit, authHandler.Login)

		// 管理员鉴权保护组
		protectedGroup := adminGroup.Group("", adminAuth)
		{
			protectedGroup.GET("/verify", authHandler.Verify)
			protectedGroup.POST("/logout", authHandler.Logout)

			// 统计看板与操作流水
			protectedGroup.GET("/dashboard", dashboardHandler.Dashboard)
			protectedGroup.GET("/capacity", dashboardHandler.Capacity)
			protectedGroup.GET("/collection/list", adminFileHandler.Collections)
			protectedGroup.GET("/collection/detail", adminFileHandler.Collection)
			protectedGroup.POST("/collection/revoke", adminFileHandler.RevokeCollection)
			protectedGroup.GET("/activities", dashboardHandler.Activities)

			// 系统配置热更新
			protectedGroup.GET("/config/get", adminConfigHandler.GetConfig)
			protectedGroup.PATCH("/config/update", adminConfigHandler.UpdateConfig)

			// 服务器本地目录穿透浏览与分享
			protectedGroup.GET("/local/lists", localHandler.ListFiles)
			protectedGroup.POST("/local/share", localHandler.ShareFile)
			protectedGroup.DELETE("/local/delete", localHandler.DeleteFile)

			// 文件列表、详情与治理
			protectedGroup.GET("/file/list", adminFileHandler.ListFiles)
			protectedGroup.GET("/file/events", adminFileHandler.Events)
			protectedGroup.GET("/file/detail", adminFileHandler.GetFileDetail)
			protectedGroup.POST("/file/detail", adminFileHandler.GetFileDetail)
			protectedGroup.DELETE("/file/delete", adminFileHandler.DeleteFile)
			protectedGroup.DELETE("/file/batch-delete", adminFileHandler.BatchDeleteFiles)
			protectedGroup.POST("/file/batch-delete", adminFileHandler.BatchDeleteFiles)
			protectedGroup.PATCH("/file/update", adminFileHandler.UpdateFile)
			protectedGroup.PATCH("/file/batch-update", adminFileHandler.BatchUpdateFiles)
			protectedGroup.POST("/file/batch-update", adminFileHandler.BatchUpdateFiles)
			protectedGroup.PATCH("/file/policy-action", adminFileHandler.PolicyAction)
			protectedGroup.POST("/file/policy-action", adminFileHandler.PolicyAction)
			protectedGroup.PATCH("/file/batch-policy-action", adminFileHandler.BatchPolicyAction)
			protectedGroup.POST("/file/batch-policy-action", adminFileHandler.BatchPolicyAction)
			protectedGroup.PATCH("/file/metadata", adminFileHandler.UpdateMetadata)
			protectedGroup.POST("/file/metadata", adminFileHandler.UpdateMetadata)
			protectedGroup.GET("/file/view-presets", adminFileHandler.ListViewPresets)
			protectedGroup.POST("/file/view-presets", adminFileHandler.SaveViewPreset)
			protectedGroup.PATCH("/file/view-presets", adminFileHandler.SaveViewPreset)
			protectedGroup.DELETE("/file/view-presets", adminFileHandler.DeleteViewPreset)
			protectedGroup.POST("/file/view-presets/delete", adminFileHandler.DeleteViewPreset)
			protectedGroup.GET("/file/download", adminFileHandler.DownloadFile)
			protectedGroup.HEAD("/file/download", adminFileHandler.DownloadFile)
			protectedGroup.GET("/file/preview", adminFileHandler.PreviewFile)
		}
	}

	// 注册前端静态资源与 SPA 单页兜底路由
	RegisterStaticAndSPA(engine, db, cfgMgr, basePath)
	return nil
}
