package config

import (
	"fmt"
	"time"

	"go-im-demo/internal/logger"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

var DB *gorm.DB

func WaitForMySQL(cfg MySQLConfig) {
	dsn := cfg.DSN()
	for i := 0; i < 30; i++ {
		db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
		if err == nil {
			sqlDB, _ := db.DB()
			if sqlDB.Ping() == nil {
				sqlDB.Close()
				return
			}
			sqlDB.Close()
		}
		logger.L.Infow("等待MySQL就绪", "attempt", i+1)
		time.Sleep(2 * time.Second)
	}
	logger.L.Fatal("MySQL未能就绪，退出")
}

func InitMysql(cfg MySQLConfig) {
	dsn := cfg.DSN()
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		panic("连接数据库失败：" + err.Error())
	}

	sqlDB, err := db.DB()
	if err != nil {
		panic("获取数据库实例失败：" + err.Error())
	}
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)

	DB = db
	fmt.Println("连接数据库成功！")
}

func CloseDB() {
	if DB != nil {
		sqlDB, err := DB.DB()
		if err == nil {
			sqlDB.Close()
		}
	}
}
