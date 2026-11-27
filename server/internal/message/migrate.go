package message

import (
	"fuzhan/internal/appmeta"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"

	"gorm.io/gorm"
)

// alertMessageMigrationKey 迁移门控键：写入 app_meta 后不再重复迁移。
const alertMessageMigrationKey = "message.migrate_alert_messages"

// MigrateAlertMessages 把旧 alert_messages 表的存量告警一次性搬入统一消息表。
// 幂等：以 appmeta 版本 token 门控，只执行一次；旧表保留不删，便于回滚兜底。
func MigrateAlertMessages(db *gorm.DB) {
	if db == nil || !db.Migrator().HasTable(&models.AlertMessage{}) {
		return
	}

	appmeta.RunOnce(db, alertMessageMigrationKey, "v1", func() error {
		var alerts []models.AlertMessage
		if err := db.Order("id ASC").Find(&alerts).Error; err != nil {
			return err
		}
		if len(alerts) == 0 {
			return nil
		}
		return db.Transaction(func(tx *gorm.DB) error {
			for _, a := range alerts {
				msg := models.Message{
					Category:   models.MessageCategoryStorageAlert,
					Level:      a.Level,
					Audience:   models.MessageAudienceAdmin,
					Title:      a.Title,
					Content:    a.Content,
					Link:       "/admin/messages?category=storage_alert",
					Count:      1,
					Read:       a.Read,
					LastSeenAt: a.CreatedAt,
					CreatedAt:  a.CreatedAt,
				}
				if err := tx.Create(&msg).Error; err != nil {
					return err
				}
			}
			utils.Info("存量存储告警已迁入消息中心", utils.Int("count", len(alerts)))
			return nil
		})
	})
}
