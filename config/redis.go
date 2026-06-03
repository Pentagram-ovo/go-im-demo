package config

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

var Rdb *redis.Client

func InitRedis(cfg RedisConfig) {
	Rdb = redis.NewClient(&redis.Options{
		Addr:     cfg.Addr(),
		Password: cfg.Password,
		DB:       cfg.DB,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := Rdb.Ping(ctx).Result()
	if err != nil {
		panic("redis 连接失败：" + err.Error())
	}
	println("redis 连接成功")
}

func CloseRedis() {
	if Rdb != nil {
		Rdb.Close()
	}
}
