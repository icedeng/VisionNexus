package event

// ONVIFSubscription 只持久化管理员启用的设备。订阅地址及凭据随连接回收。
type ONVIFSubscription struct {
	DID        string `gorm:"column:did;primaryKey;size:128"`
	Generation string `gorm:"size:36;not null"`
}

func (ONVIFSubscription) TableName() string { return "onvif_event_subscriptions" }
