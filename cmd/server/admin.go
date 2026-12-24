package main

import (
	"fmt"
	"os"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Open the existing database without running migrations, starting background
// tasks or changing the live server's startup timestamp.
func adminCommand(args []string, path string) error {
	if len(args) != 2 || args[0] != "admin" || (args[1] != "recover" && args[1] != "status") {
		return fmt.Errorf("用法: filecodebox [-c config.yaml] admin status|recover")
	}
	cfg := config.DefaultStaticConfig()
	if _, err := os.Stat(path); err == nil {
		cfg, err = config.LoadStaticConfig(path)
		if err != nil {
			return err
		}
	} else if !os.IsNotExist(err) || path != "configs/config.yaml" {
		return err
	}
	if _, err := os.Stat(cfg.Database.DSN); err != nil {
		return err
	}
	db, err := gorm.Open(sqlitedb.Open(cfg.Database.DSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return err
	}
	conn, err := db.DB()
	if err != nil {
		return err
	}
	defer conn.Close()
	var row model.KeyValue
	if err := db.Where("key = ?", "settings").Take(&row).Error; err != nil {
		return err
	}
	current, err := repository.LoadDynamicConfig(db)
	if err != nil {
		return err
	}
	account := current.Passkeys
	if account == nil {
		return fmt.Errorf("此数据库未启用通行密钥模式")
	}
	fmt.Printf("FileCodeBox · %s%s#/admin/recovery\n通行密钥 %d 个，离线恢复码剩余 %d 个。\n", account.Origin, cfg.Server.BasePath, len(account.Keys), len(account.Recovery))
	if args[1] == "recover" {
		code, err := repository.IssueEmergency(db)
		if err != nil {
			return err
		}
		fmt.Println("一次性绑定码（10 分钟内有效，仅在上述站点输入）")
		fmt.Println(code)
		fmt.Println("注册成功后旧密钥、旧会话及旧恢复码失效，请保存新恢复码。")
	}
	return nil
}
