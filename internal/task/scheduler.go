package task

import (
	"context"
	"log/slog"

	"filecodebox/internal/config"
	"filecodebox/internal/storage"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

// Scheduler 常驻后台定时任务调度引擎
type Scheduler struct {
	cron       *cron.Cron
	db         *gorm.DB
	cfgMgr     *config.ConfigManager
	driver     storage.Driver
	uploadRoot string
}

func NewScheduler(db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver, uploadRoot string) *Scheduler {
	return &Scheduler{
		cron:       cron.New(cron.WithSeconds()),
		db:         db,
		cfgMgr:     cfgMgr,
		driver:     driver,
		uploadRoot: uploadRoot,
	}
}

// Start 启动后台定时任务调度器并注册各项周期性垃圾回收任务
func (s *Scheduler) Start() error {
	ctx := context.Background()

	// 1. 每 10 分钟执行一次过期文件清理与空文件夹修剪 (@every 10m)
	_, err := s.cron.AddFunc("0 */10 * * * *", func() {
		slog.Info("开始执行过期文件与垃圾回收任务...")
		CleanExpiredFiles(ctx, s.db, s.cfgMgr, s.driver, s.uploadRoot)
		slog.Info("过期文件与垃圾回收任务执行完毕")
	})
	if err != nil {
		return err
	}

	// 2. 每 15 分钟执行一次过期预签名直传会话清理 (@every 15m)
	_, err = s.cron.AddFunc("0 */15 * * * *", func() {
		slog.Info("开始执行超时预签名直传会话清理...")
		CleanExpiredPresignSessions(ctx, s.db, s.cfgMgr, s.driver)
		slog.Info("超时预签名会话清理完毕")
	})
	if err != nil {
		return err
	}

	// 3. 每 1 小时执行一次孤立分片与未完成上传任务清道夫 (@every 1h)
	_, err = s.cron.AddFunc("0 0 */1 * * *", func() {
		slog.Info("开始执行未完成分片上传任务清道夫...")
		CleanIncompleteUploads(ctx, s.db, s.cfgMgr, s.driver)
		slog.Info("未完成分片上传任务清道夫执行完毕")
	})
	if err != nil {
		return err
	}

	s.cron.Start()
	slog.Info("后台定时任务调度引擎已平滑启动")
	return nil
}

// Stop 优雅关闭调度引擎，等待正在运行的任务退出
func (s *Scheduler) Stop() context.Context {
	slog.Info("正在优雅关闭后台调度器...")
	return s.cron.Stop()
}
