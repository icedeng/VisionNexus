package ipc

import (
	"context"

	"github.com/ixugo/goddd/pkg/orm"
)

// ONVIF SOAP 需要完整目录。用 GORM 的 Limit(-1) 取消分页，避免在排序键相同的记录间翻页。
// 管理端和排障接口仍使用原分页器。
type onvifCatalogPager struct{}

func (onvifCatalogPager) Limit() int  { return -1 }
func (onvifCatalogPager) Offset() int { return 0 }

func (c Core) ListONVIFChannels(ctx context.Context) ([]*Channel, error) {
	var rows []*Channel
	_, err := c.store.Channel().List(ctx, &rows, onvifCatalogPager{}, channelFilters(&FindChannelInput{})...)
	return rows, err
}

func (c Core) ListONVIFDevices(ctx context.Context) ([]*Device, error) {
	var rows []*Device
	opts := deviceListOptions(ctx, []orm.QueryOption{orm.OrderBy("created_at DESC")})
	_, err := c.store.Device().List(ctx, &rows, onvifCatalogPager{}, opts...)
	return rows, err
}
