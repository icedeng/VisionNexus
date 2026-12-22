package ipc

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
)

// RTMPPublishKey 只在生成推流地址和校验回调时派生，不存储可直接推流的密钥。
// 旧库的随机值为空，升级后也按通道 ID 隔离，不接受旧共享签名。
func (ch *Channel) RTMPPublishKey(secret string) string {
	if secret == "" || ch.ID == "" || ch.GetType() != TypeRTMP || ch.Config.IsAuthDisabled {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("visionnexus/rtmp/v1\x00" + ch.ID + "\x00" + ch.RTMPKeyNonce))
	return hex.EncodeToString(mac.Sum(nil))
}

func (c Core) ResetRTMPPublishKey(ctx context.Context, id string) (*Channel, error) {
	row := new(Channel)
	err := c.store.Channel().Update(ctx, row, func(ch *Channel) error {
		if ch.GetType() != TypeRTMP || ch.Config.IsAuthDisabled {
			return reason.ErrBadRequest.WithMsg("仅开启推流鉴权的 RTMP 通道可以重置密钥")
		}
		ch.RTMPKeyNonce = rand.Text()
		return nil
	}, orm.Where("id=?", id))
	if orm.IsErrRecordNotFound(err) {
		return nil, reason.ErrNotFound.WithMsg("推流通道不存在")
	}
	return row, err
}

var errPublishRejected = errors.New("推流鉴权失败")

// 校验与写入使用同一行锁，重置或改绑完成后不能拿旧快照确认新连接。
func (c Core) AcceptRTMPPublish(ctx context.Context, app, stream, secret string, params map[string]string) (bool, error) {
	err := c.store.Channel().Update(ctx, new(Channel), func(ch *Channel) error {
		if ch.GetType() != TypeRTMP || !ch.MatchesStream(params["media_server_id"], app, stream) {
			return errPublishRejected
		}
		if !ch.Config.IsAuthDisabled {
			key := ch.RTMPPublishKey(secret)
			if key == "" || !hmac.Equal([]byte(key), []byte(params["sign"])) {
				return errPublishRejected
			}
		}
		now := orm.Now()
		ch.IsOnline = true
		ch.Config.Session, ch.Config.PushedAt = params["session"], &now
		return nil
	}, orm.Where("type=? AND app=? AND stream=?", TypeRTMP, app, stream))
	if errors.Is(err, errPublishRejected) || orm.IsErrRecordNotFound(err) {
		return false, nil
	}
	return err == nil, err
}
