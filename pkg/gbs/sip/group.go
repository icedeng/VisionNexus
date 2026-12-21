package sip

import "slices"

// MessageReceive 是分派命令前需要读取的 XML 字段。
type MessageReceive struct {
	CmdType string `xml:"CmdType"`
	SN      int    `xml:"SN"`
}

type RouteGroup struct {
	s           *Server
	method      string
	middlewares []HandlerFunc
}

func newRouteGroup(method string, server *Server, handlers ...HandlerFunc) *RouteGroup {
	return &RouteGroup{s: server, method: method, middlewares: handlers}
}

func (g *RouteGroup) Use(handlers ...HandlerFunc) *RouteGroup {
	g.middlewares = append(g.middlewares, handlers...)
	return g
}

// 注册时冻结该命令的中间件顺序，避免后续注册复用切片容量。
func (g *RouteGroup) Handle(command string, handlers ...HandlerFunc) {
	chain := slices.Concat(g.middlewares, handlers)
	g.s.addRoute(g.method+"-"+command, chain...)
}
