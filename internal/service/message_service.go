package service

import (
	"go-im-demo/internal/logger"
	"go-im-demo/internal/model"

	"gorm.io/gorm"
)

type MessageService struct {
	Db       *gorm.DB
	saveChan chan model.Message
}

func NewMessageService(db *gorm.DB) *MessageService {
	ms := &MessageService{
		Db:       db,
		saveChan: make(chan model.Message, 100),
	}
	go ms.saveWorker()
	return ms
}

func (s *MessageService) SaveMessage(msg model.Message) {
	select {
	case s.saveChan <- msg:
	default:
		logger.L.Warn("消息落库通道满，丢弃消息")
	}
}

func (s *MessageService) saveWorker() {
	for msg := range s.saveChan {
		if err := s.Db.Create(&msg).Error; err != nil {
			logger.L.Errorw("消息落库失败", "error", err)
		}
	}
}

func (s *MessageService) GetHistory(userID1, userID2 uint, page, size int) ([]model.Message, int64, error) {
	query := s.Db.Model(&model.Message{}).
		Where("(from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?)",
			userID1, userID2, userID2, userID1)

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var messages []model.Message
	offset := (page - 1) * size
	err := query.Order("created_at desc").
		Offset(offset).
		Limit(size).
		Find(&messages).Error
	return messages, total, err
}

func (s *MessageService) GetUnreadMessages(userID uint) ([]model.Message, error) {
	var msgs []model.Message
	err := s.Db.Where("to_id = ? AND is_read = ?", userID, false).
		Order("created_at asc").
		Find(&msgs).Error
	return msgs, err
}

func (s *MessageService) MarkAsRead(msgID uint) error {
	return s.Db.Model(&model.Message{}).Where("id = ?", msgID).
		Update("is_read", true).Error
}
