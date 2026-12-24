package httpx

import (
	"io"
	"net/http"
	"os"
	"path"
	"strings"
)

// DefaultWriter and DefaultErrorWriter mirror standard output streams for access/recovery logs.
var (
	DefaultWriter      io.Writer = os.Stdout
	DefaultErrorWriter io.Writer = os.Stderr
)

type routeLeaf struct {
	pattern  string
	handlers []HandlerFunc
}

type routeNode struct {
	staticChildren map[string]*routeNode
	paramName      string
	paramChild     *routeNode
	exact          *routeLeaf
	trailingSlash  *routeLeaf
}

// Engine is a lightweight stdlib net/http router with middleware chaining,
// route groups, path parameters, FullPath() tracking, and NoRoute fallback.
type Engine struct {
	RouterGroup
	middlewares []HandlerFunc
	trees       map[string]*routeNode
	noRoute     []HandlerFunc
}

// RouterGroup associates a path prefix and middleware stack with route registrations.
type RouterGroup struct {
	engine   *Engine
	basePath string
	handlers []HandlerFunc
}

// New creates a fresh Engine without default middlewares.
func New() *Engine {
	e := &Engine{
		trees: make(map[string]*routeNode),
	}
	e.RouterGroup = RouterGroup{
		engine:   e,
		basePath: "/",
	}
	return e
}

func (e *Engine) Use(middlewares ...HandlerFunc) {
	e.middlewares = append(e.middlewares, middlewares...)
}

func (e *Engine) NoRoute(handlers ...HandlerFunc) {
	e.noRoute = append([]HandlerFunc(nil), handlers...)
}

func (g *RouterGroup) Use(middlewares ...HandlerFunc) {
	g.handlers = append(g.handlers, middlewares...)
}

func (g *RouterGroup) Group(relativePath string, handlers ...HandlerFunc) *RouterGroup {
	return &RouterGroup{
		engine:   g.engine,
		basePath: joinPaths(g.basePath, relativePath),
		handlers: combineHandlers(g.handlers, handlers),
	}
}

func (g *RouterGroup) Handle(httpMethod, relativePath string, handlers ...HandlerFunc) {
	absolutePath := joinPaths(g.basePath, relativePath)
	chain := combineHandlers(g.handlers, handlers)
	g.engine.addRoute(httpMethod, absolutePath, chain)
}

func (g *RouterGroup) GET(relativePath string, handlers ...HandlerFunc) {
	g.Handle(http.MethodGet, relativePath, handlers...)
}

func (g *RouterGroup) POST(relativePath string, handlers ...HandlerFunc) {
	g.Handle(http.MethodPost, relativePath, handlers...)
}

func (g *RouterGroup) PUT(relativePath string, handlers ...HandlerFunc) {
	g.Handle(http.MethodPut, relativePath, handlers...)
}

func (g *RouterGroup) PATCH(relativePath string, handlers ...HandlerFunc) {
	g.Handle(http.MethodPatch, relativePath, handlers...)
}

func (g *RouterGroup) DELETE(relativePath string, handlers ...HandlerFunc) {
	g.Handle(http.MethodDelete, relativePath, handlers...)
}

func (g *RouterGroup) HEAD(relativePath string, handlers ...HandlerFunc) {
	g.Handle(http.MethodHead, relativePath, handlers...)
}

func (g *RouterGroup) OPTIONS(relativePath string, handlers ...HandlerFunc) {
	g.Handle(http.MethodOptions, relativePath, handlers...)
}

var anyMethods = []string{
	http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
	http.MethodHead, http.MethodOptions, http.MethodDelete,
}

func (g *RouterGroup) Any(relativePath string, handlers ...HandlerFunc) {
	for _, method := range anyMethods {
		g.Handle(method, relativePath, handlers...)
	}
}

func (e *Engine) addRoute(method, pattern string, handlers []HandlerFunc) {
	root := e.trees[method]
	if root == nil {
		root = &routeNode{}
		e.trees[method] = root
	}
	segments, trailing := splitRoutePath(pattern)
	node := root
	for _, seg := range segments {
		if strings.HasPrefix(seg, ":") {
			name := seg[1:]
			if node.paramChild == nil {
				node.paramChild = &routeNode{}
				node.paramName = name
			}
			node = node.paramChild
		} else {
			if node.staticChildren == nil {
				node.staticChildren = make(map[string]*routeNode)
			}
			child := node.staticChildren[seg]
			if child == nil {
				child = &routeNode{}
				node.staticChildren[seg] = child
			}
			node = child
		}
	}
	leaf := &routeLeaf{pattern: pattern, handlers: handlers}
	if trailing {
		node.trailingSlash = leaf
	} else {
		node.exact = leaf
	}
}

func (e *Engine) match(method, reqPath string) (*routeLeaf, Params) {
	root := e.trees[method]
	if root == nil {
		return nil, nil
	}
	segments, trailing := splitRoutePath(reqPath)
	var params Params
	leaf, ok := matchNode(root, segments, trailing, &params)
	if !ok {
		return nil, nil
	}
	return leaf, params
}

func matchNode(node *routeNode, segments []string, trailing bool, params *Params) (*routeLeaf, bool) {
	if len(segments) == 0 {
		if trailing {
			return node.trailingSlash, node.trailingSlash != nil
		}
		return node.exact, node.exact != nil
	}
	seg := segments[0]
	rest := segments[1:]
	if node.staticChildren != nil {
		if child, ok := node.staticChildren[seg]; ok {
			if leaf, found := matchNode(child, rest, trailing, params); found {
				return leaf, true
			}
		}
	}
	if node.paramChild != nil && seg != "" {
		prevLen := len(*params)
		*params = append(*params, Param{Key: node.paramName, Value: seg})
		if leaf, found := matchNode(node.paramChild, rest, trailing, params); found {
			return leaf, true
		}
		*params = (*params)[:prevLen]
	}
	return nil, false
}

// ServeHTTP dispatches incoming requests through global middlewares and the
// matched route handler (or trailing-slash redirect / NoRoute fallback).
func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Path
	if reqPath == "" {
		reqPath = "/"
	}
	leaf, params := e.match(r.Method, reqPath)

	c := &Context{
		Writer:  newResponseWriter(w),
		Request: r,
		Params:  params,
		index:   -1,
	}

	if leaf != nil {
		c.fullPath = leaf.pattern
		c.handlers = combineHandlers(e.middlewares, leaf.handlers)
	} else {
		fallback := e.noRoute
		if len(fallback) == 0 {
			fallback = []HandlerFunc{defaultNotFound}
		}
		// Check if toggling the trailing slash matches a registered route
		// (only executed if global middlewares such as urls.Middleware do not abort).
		altPath := toggleTrailingSlash(reqPath)
		if altPath != reqPath {
			if altLeaf, _ := e.match(r.Method, altPath); altLeaf != nil {
				redirectCode := http.StatusTemporaryRedirect
				if r.Method == http.MethodGet {
					redirectCode = http.StatusMovedPermanently
				}
				target := altPath
				if r.URL.RawQuery != "" {
					target += "?" + r.URL.RawQuery
				}
				fallback = []HandlerFunc{func(ctx *Context) {
					ctx.Redirect(redirectCode, target)
				}}
			}
		}
		c.handlers = combineHandlers(e.middlewares, fallback)
	}

	c.Next()
	c.Writer.WriteHeaderNow()
}

func defaultNotFound(c *Context) {
	c.String(http.StatusNotFound, "404 page not found")
}

func toggleTrailingSlash(p string) string {
	if p == "/" {
		return "/"
	}
	if strings.HasSuffix(p, "/") {
		return strings.TrimSuffix(p, "/")
	}
	return p + "/"
}

func splitRoutePath(p string) ([]string, bool) {
	if p == "" || p == "/" {
		return nil, true
	}
	trailing := strings.HasSuffix(p, "/")
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil, trailing
	}
	return strings.Split(trimmed, "/"), trailing
}

func joinPaths(absolutePath, relativePath string) string {
	if relativePath == "" {
		if absolutePath == "" {
			return "/"
		}
		return absolutePath
	}
	finalPath := path.Join(absolutePath, relativePath)
	if !strings.HasPrefix(finalPath, "/") {
		finalPath = "/" + finalPath
	}
	if relativePath[len(relativePath)-1] == '/' && finalPath[len(finalPath)-1] != '/' {
		finalPath += "/"
	}
	return finalPath
}

func combineHandlers(a, b []HandlerFunc) []HandlerFunc {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	merged := make([]HandlerFunc, len(a)+len(b))
	copy(merged, a)
	copy(merged[len(a):], b)
	return merged
}
