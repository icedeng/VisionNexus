package statapi

import (
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/plugin/stat"
	"github.com/ixugo/goddd/pkg/web"
)

func Register(g gin.IRouter, hf ...gin.HandlerFunc) {
	g.Group("/stats", hf...).GET("", web.WrapH(findStat))
}
func findStat(_ *gin.Context, _ *struct{}) (gin.H, error) {
	exe, _ := os.Executable()
	used, total := stat.MainDisk()
	disk := gin.H{"name": filepath.Dir(exe), "total": total, "used": used}
	return gin.H{"disk": []gin.H{disk}, "net": stat.GetNetData(), "cpu": stat.GetCPUData(), "mem": stat.GetMemData()}, nil
}
