package model

import (
	"go-im-demo/config"
	"time"
)

type Room struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Name      string    `gorm:"uniqueIndex;size:64;not null" json:"name"`
	CreatedBy uint      `gorm:"not null" json:"created_by"`
	Password  string    `gorm:"size:64" json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

type RoomMember struct {
	ID       uint      `gorm:"primaryKey" json:"id"`
	RoomID   uint      `gorm:"index;not null" json:"room_id"`
	UserID   uint      `gorm:"index;not null" json:"user_id"`
	JoinedAt time.Time `json:"joined_at"`
}

type RoomMessage struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	RoomID    uint      `gorm:"index;not null" json:"room_id"`
	FromID    uint      `gorm:"index;not null" json:"from_id"`
	Content   string    `gorm:"type:text;not null" json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

func InitRoomTables() {
	config.DB.AutoMigrate(&Room{}, &RoomMember{}, &RoomMessage{})
}
