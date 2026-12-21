package m

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

// 业务码用于响应正文。HTTP 映射仍可由集成方覆盖。
const (
	StatusAuthERR   = "1000"
	StatusDBERR     = "1001"
	StatusParamsERR = "1002"
	StatusSysERR    = "1003"
	StatusSucc      = "0"
	DeviceStatusON  = "ON"
	DeviceStatusOFF = "OFF"
	StreamTypePush  = "push"
	StreamTypePull  = "pull"
)

var CC = map[string]int{
	StatusAuthERR:   http.StatusUnauthorized,
	StatusDBERR:     http.StatusServiceUnavailable,
	StatusParamsERR: http.StatusBadRequest,
	StatusSysERR:    http.StatusInternalServerError,
	StatusSucc:      http.StatusOK,
}

type Response struct {
	Data  any    `json:"data"`
	MsgID string `json:"msgid"`
	Code  string `json:"code"`
}

func JsonResponse(c *gin.Context, code string, data any) {
	out := Response{Code: code, MsgID: c.GetString("msgid"), Data: data}
	if cause, ok := data.(error); ok {
		out.Data = cause.Error()
	}
	c.JSON(CC[code], out)
}

func pageNumber(c *gin.Context, key string, fallback int) int {
	n, err := strconv.Atoi(c.Query(key))
	if err != nil {
		return fallback
	}
	return n
}
func GetSkip(c *gin.Context) int  { return pageNumber(c, "skip", 0) }
func GetLimit(c *gin.Context) int { return pageNumber(c, "limit", 20) }
func GetSort(c *gin.Context) string {
	if sort := c.Query("sort"); sort != "" {
		return sort
	}
	return "-addtime"
}
