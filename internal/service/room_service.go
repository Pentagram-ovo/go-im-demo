package service

import (
	"errors"
	"time"

	"go-im-demo/internal/middleware"
	"go-im-demo/internal/model"

	"gorm.io/gorm"
)

type RoomService struct {
	Db *gorm.DB
}

func NewRoomService(db *gorm.DB) *RoomService {
	return &RoomService{Db: db}
}

func (s *RoomService) CreateRoom(name string, creatorID uint, password string) (*model.Room, error) {
	if name == "" {
		return nil, errors.New("房间名不能为空")
	}

	var exist model.Room
	if err := s.Db.Where("name = ?", name).First(&exist).Error; err == nil {
		return nil, errors.New("房间已存在")
	}

	hashPassword := ""
	if password != "" {
		hash, err := middleware.HashPassword(password)
		if err != nil {
			return nil, errors.New("房间密码加密失败")
		}
		hashPassword = hash
	}
	room := model.Room{
		Name:      name,
		CreatedBy: creatorID,
		Password:  hashPassword,
	}
	if err := s.Db.Create(&room).Error; err != nil {
		return nil, errors.New("创建房间失败")
	}

	// 创建者自动加入房间
	member := model.RoomMember{
		RoomID:   room.ID,
		UserID:   creatorID,
		JoinedAt: time.Now(),
	}
	s.Db.Create(&member)

	return &room, nil
}

func (s *RoomService) JoinRoom(roomID, userID uint) error {
	var count int64
	s.Db.Model(&model.RoomMember{}).
		Where("room_id = ? AND user_id = ?", roomID, userID).
		Count(&count)
	if count > 0 {
		return nil // already in room
	}

	member := model.RoomMember{
		RoomID:   roomID,
		UserID:   userID,
		JoinedAt: time.Now(),
	}
	return s.Db.Create(&member).Error
}

func (s *RoomService) LeaveRoom(roomID, userID uint) error {
	return s.Db.Where("room_id = ? AND user_id = ?", roomID, userID).
		Delete(&model.RoomMember{}).Error
}

func (s *RoomService) GetAllRooms() ([]model.Room, error) {
	var rooms []model.Room
	err := s.Db.Order("id").Find(&rooms).Error
	return rooms, err
}

func (s *RoomService) GetUserRooms(userID uint) ([]model.Room, error) {
	var rooms []model.Room
	err := s.Db.Raw(
		"SELECT r.* FROM rooms r INNER JOIN room_members m ON r.id = m.room_id WHERE m.user_id = ? ORDER BY r.id",
		userID,
	).Scan(&rooms).Error
	return rooms, err
}

func (s *RoomService) GetRoomByName(name string) (*model.Room, error) {
	var room model.Room
	err := s.Db.Where("name = ?", name).First(&room).Error
	if err != nil {
		return nil, errors.New("房间不存在")
	}
	return &room, nil
}

func (s *RoomService) GetRoomMembers(roomID uint) ([]model.RoomMember, error) {
	var members []model.RoomMember
	err := s.Db.Where("room_id = ?", roomID).Find(&members).Error
	return members, err
}

func (s *RoomService) IsMember(roomID, userID uint) bool {
	var count int64
	s.Db.Model(&model.RoomMember{}).
		Where("room_id = ? AND user_id = ?", roomID, userID).
		Count(&count)
	return count > 0
}

func (s *RoomService) GetRoomMessages(roomID uint, page, size int) ([]model.RoomMessage, int64, error) {
	query := s.Db.Model(&model.RoomMessage{}).Where("room_id = ?", roomID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var msgs []model.RoomMessage
	offset := (page - 1) * size
	err := query.Order("created_at desc").Offset(offset).Limit(size).Find(&msgs).Error
	return msgs, total, err
}

func (s *RoomService) SaveRoomMessage(msg *model.RoomMessage) error {
	return s.Db.Create(msg).Error
}
