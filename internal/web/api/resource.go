package api

import "github.com/gin-gonic/gin"

// pageResult 保留原来的空切片、总数和错误，不改变接口的空值语义。
func pageResult[T any](items []T, total int64, err error) (any, error) {
	return gin.H{"total": total, "items": items}, err
}

type resourceID[T any] struct {
	ID T `uri:"id" binding:"required"`
}

func registerStreamResource(g gin.IRouter, list, get, update, create, remove gin.HandlerFunc) {
	g.GET("", list)
	g.GET("/:id", get)
	g.PUT("/:id", update)
	g.POST("", create)
	g.DELETE("/:id", remove)
}
