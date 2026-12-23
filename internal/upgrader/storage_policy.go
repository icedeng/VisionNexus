package upgrader

import (
	"context"
	"errors"
)

// StoragePolicy 的零值保留全部。已有站点只继承显式保存过的备份份数。
type StoragePolicy struct {
	BackupKeep  int `json:"backup_keep" minimum:"0" maximum:"100"`
	PackageKeep int `json:"package_keep" minimum:"0" maximum:"100"`
	ImageKeep   int `json:"image_keep" minimum:"0" maximum:"100"`
	HistoryKeep int `json:"history_keep" minimum:"0" maximum:"10000"`
}

func (s StoragePolicy) validate() error {
	if s.BackupKeep < 0 || s.BackupKeep > maxBackupKeep || s.PackageKeep < 0 || s.PackageKeep > 100 || s.ImageKeep < 0 || s.ImageKeep > 100 || s.HistoryKeep < 0 || s.HistoryKeep > 10000 {
		return errors.New("备份、发布包和镜像保留数需为 0 至 100，历史记录保留数需为 0 至 10000")
	}
	return nil
}

type StoragePolicyInput struct {
	Version int64          `json:"version"`
	Storage *StoragePolicy `json:"storage"`
}

func (c *Center) SetStoragePolicy(ctx context.Context, input StoragePolicyInput, actor string) error {
	if input.Storage == nil || actor == "" {
		return errors.New("请提供管理员身份与完整存储策略")
	}
	p := c.Policy()
	if p.Version != input.Version {
		return errors.New("策略已变化，请刷新后重试")
	}
	storage := *input.Storage
	p.Storage = &storage
	p.BackupKeep = storage.BackupKeep
	if err := storage.validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.persistPolicy(p, actor)
}
