package ipc

import (
	"math"

	"gorm.io/gorm"
)

// retentionOverflowIDs 供同一条 DELETE 按当前排序选择超量记录，调用方先限定范围并按保留优先级排序。
// MySQL 的 OFFSET 必须配合 LIMIT，且删除目标表时需要通过派生表读取候选 ID。
func retentionOverflowIDs(db, ordered *gorm.DB, keep int) *gorm.DB {
	ids := ordered.Select("id").Offset(keep)
	if db.Name() == "mysql" {
		ids = ids.Limit(math.MaxInt)
	}
	return db.Table("(?) AS retention_overflow", ids).Select("id")
}
