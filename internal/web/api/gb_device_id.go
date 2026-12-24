package api

import (
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ixugo/goddd/pkg/reason"
)

// 只建议编号，不预建档案。并发保存仍由 devices.device_id 唯一索引裁决。
func (a IPCAPI) availableGBDeviceID(c *gin.Context, _ *struct{}) (gin.H, error) {
	info, err := a.uc.ConfigAPI.getConfigInfo(c, nil)
	if err != nil {
		return nil, err
	}
	access := info.AccessInfo
	prefix := access.Domain
	if len(prefix) != 10 || strings.Trim(prefix, "0123456789") != "" {
		if len(access.ID) < 10 || strings.Trim(access.ID[:10], "0123456789") != "" {
			return nil, reason.ErrBadRequest.WithMsg("无法取得 10 位国标域，请检查 SIP 配置或手动填写设备编号")
		}
		prefix = access.ID[:10]
	}
	// 与添加设备接口的摄像机示例一致，1320 后接六位序号。
	prefix += "1320"
	var ids []string
	err = a.uc.DB.WithContext(c.Request.Context()).Raw(`SELECT device_id FROM devices WHERE device_id LIKE ?
		UNION ALL SELECT channel_id FROM channels WHERE channel_id LIKE ?`, prefix+"%", prefix+"%").Scan(&ids).Error
	if err != nil {
		return nil, reason.ErrDB.WithMsg("查询已用国标编号失败")
	}
	used := map[string]bool{access.ID: true}
	for _, id := range ids {
		used[id] = true
	}
	const serials = 999999
	start := rand.IntN(serials)
	for offset := range serials {
		id := fmt.Sprintf("%s%06d", prefix, (start+offset)%serials+1)
		if !used[id] {
			c.Header("Cache-Control", "private, no-store")
			return gin.H{"device_id": id}, nil
		}
	}
	return nil, reason.ErrBadRequest.WithMsg("当前国标域的摄像机编号已用完，请手动填写")
}
