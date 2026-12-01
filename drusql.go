// Package drusql 是一个 SQL 模板引擎：把带 {{ }} 占位符的模板编译成
// “SQL 文本 + 绑定参数列表”，支持 MySQL、PostgreSQL、Oracle 和 SQL Server。
//
// 引擎只负责绑定值和执行控制流（if / for / set / validate），不裁剪 SQL；
// SQL 的正确性由模板作者负责。完整语法见 README。
package drusql

import (
	"fmt"
	"strconv"
	"strings"
)

// Dialect 决定参数占位符的形式。
type Dialect int

const (
	MySQL      Dialect = iota // ?
	PostgreSQL                // $1
	Oracle                    // :1
	SQLServer                 // @p1
)

func (d Dialect) String() string {
	switch d {
	case MySQL:
		return "mysql"
	case PostgreSQL:
		return "postgresql"
	case Oracle:
		return "oracle"
	case SQLServer:
		return "sqlserver"
	}
	return "unknown"
}

func (d Dialect) placeholder(n int) string {
	switch d {
	case PostgreSQL:
		return "$" + strconv.Itoa(n)
	case Oracle:
		return ":" + strconv.Itoa(n)
	case SQLServer:
		return "@p" + strconv.Itoa(n)
	}
	return "?"
}

// Func 是自定义函数。管道左边的值作为第一个参数传入；
// 路径不存在时对应的参数是 Undefined。
type Func func(args []any) (any, error)

// Engine 持有方言和函数表。Parse 得到的模板可以并发执行；
// RegisterFunc 需要在 Parse 之前调用。
type Engine struct {
	dialect Dialect
	funcs   map[string]funcDef
}

// New 创建一个指定方言的引擎。
func New(d Dialect) *Engine {
	e := &Engine{dialect: d, funcs: make(map[string]funcDef, len(builtins))}
	for name, def := range builtins {
		e.funcs[name] = def
	}
	return e
}

// Dialect 返回引擎的方言。
func (e *Engine) Dialect() Dialect { return e.dialect }

// RegisterFunc 注册一个自定义函数，可以用 f(x, a) 或 x|f(a) 两种写法调用。
// maxArgs 为 -1 表示不限制参数个数。保留字和内置函数名不能使用。
func (e *Engine) RegisterFunc(name string, minArgs, maxArgs int, fn Func) error {
	if name == "" || !isIdentStart(name[0]) {
		return fmt.Errorf("drusql: invalid function name %q", name)
	}
	for i := 0; i < len(name); i++ {
		if !isIdentChar(name[i]) {
			return fmt.Errorf("drusql: invalid function name %q", name)
		}
	}
	if reserved[name] {
		return fmt.Errorf("drusql: %q is a reserved word", name)
	}
	if _, ok := builtins[name]; ok {
		return fmt.Errorf("drusql: %q is a built-in function", name)
	}
	if fn == nil {
		return fmt.Errorf("drusql: function %q is nil", name)
	}
	e.funcs[name] = funcDef{min: minArgs, max: maxArgs, fn: func(_ *execCtx, args []any) (any, error) {
		return fn(args)
	}}
	return nil
}

// Template 是解析后的模板，不可变，可以并发执行。
type Template struct {
	eng   *Engine
	src   string
	nodes []node
}

// Parse 解析模板。语法错误、未知函数等在这里报出，类型为 *ParseError。
func (e *Engine) Parse(src string) (*Template, error) {
	p := &tplParser{eng: e, src: src}
	if err := p.scan(); err != nil {
		return nil, err
	}
	nodes, end, endSeg, err := p.parseBlock(0)
	if err != nil {
		return nil, err
	}
	if end != "" {
		return nil, p.errAt(endSeg.pos, "unexpected {{%s}}", end)
	}
	return &Template{eng: e, src: src, nodes: nodes}, nil
}

// MustParse 与 Parse 相同，出错时 panic，适合初始化全局模板。
func (e *Engine) MustParse(src string) *Template {
	t, err := e.Parse(src)
	if err != nil {
		panic(err)
	}
	return t
}

// Result 是模板的编译结果，可以直接交给 database/sql：
//
//	db.Query(res.SQL, res.Args...)
type Result struct {
	SQL  string
	Args []any
}

// readOnlyRoots 是由调用方传入、模板里只能读不能用 set 改写的命名空间。
var readOnlyRoots = map[string]bool{"request": true, "session": true, "system": true}

// Input 是一次执行的全部外部数据。所有字段都由调用方传入，引擎不会自动填充任何值；
// 没有传的字段在模板里是 undefined。
//
//	$.request  来自客户端，不可信，需要 validate
//	$.session  来自服务端的登录态，可信，例如 user_id、tenant_id
//	$.system   来自服务端的运行环境，可信，例如 now、today
//
// 这三个命名空间在模板里都是只读的。
type Input struct {
	Body       any // $.request.body       请求体
	Query      any // $.request.query      URL 查询参数，可用 QueryValues 转换
	Header     any // $.request.header     请求头
	PathParams any // $.request.pathParams 路径参数，如 /users/{id} 里的 id

	Session any // $.session
	System  any // $.system

	// Vars 是其他根数据，键名就是 $ 下的名字，例如 {"lang": ...} 对应 $.lang。
	// 这些数据在模板里可以用 set 改写。request、session、system 三个键会被忽略。
	Vars map[string]any
}

// Data 把 Input 组装成 Exec 需要的根对象 $。
func (in Input) Data() map[string]any {
	root := make(map[string]any, len(in.Vars)+3)
	for k, v := range in.Vars {
		if !readOnlyRoots[k] {
			root[k] = v
		}
	}
	req := map[string]any{}
	for name, v := range map[string]any{"body": in.Body, "query": in.Query, "header": in.Header, "pathParams": in.PathParams} {
		if v != nil {
			req[name] = v
		}
	}
	root["request"] = req
	if in.Session != nil {
		root["session"] = in.Session
	}
	if in.System != nil {
		root["system"] = in.System
	}
	return root
}

// Request 构造模板的根数据：$.request.body、$.request.header 和 $.request.query。
// 需要路径参数、$.session 或 $.system 时改用 Input。
//
// query 是可选的第三个参数，对应 URL 查询参数：
//
//	drusql.Request(body, header)                             // 没有 query
//	drusql.Request(body, header, drusql.QueryValues(r.URL.Query()))
//
// 没有传 query 时，$.request.query 是一个空对象，
// 所以 $.request.query.xxx 是 undefined，而不会报错。
func Request(body, header any, query ...any) map[string]any {
	var q any = map[string]any{}
	if len(query) > 0 && query[0] != nil {
		q = query[0]
	}
	return map[string]any{"request": map[string]any{"body": body, "header": header, "query": q}}
}

// QueryValues 把 URL 查询参数（url.Values，即 map[string][]string）转成
// 适合模板使用的形式：
//
//   - 只出现一次的参数是字符串：?id=5            -> {"id": "5"}
//   - 出现多次的参数是数组：    ?id=1&id=2       -> {"id": ["1", "2"]}
//   - 名字以 [] 结尾的参数始终是数组，名字里去掉 []：
//     ?ids[]=1                                    -> {"ids": ["1"]}
//
// 查询参数的值都是字符串。需要数字时在模板里用 |int 转换。
func QueryValues(values map[string][]string) map[string]any {
	toArray := func(vals []string) []any {
		arr := make([]any, len(vals))
		for i, v := range vals {
			arr[i] = v
		}
		return arr
	}
	out := make(map[string]any, len(values))
	for key, vals := range values {
		if name, ok := strings.CutSuffix(key, "[]"); ok && name != "" {
			continue // 第二遍处理
		}
		switch len(vals) {
		case 0:
			out[key] = ""
		case 1:
			out[key] = vals[0]
		default:
			out[key] = toArray(vals)
		}
	}
	// ids 和 ids[] 同时出现时，以 ids[] 的数组为准
	for key, vals := range values {
		if name, ok := strings.CutSuffix(key, "[]"); ok && name != "" {
			out[name] = toArray(vals)
		}
	}
	return out
}

// Exec 执行模板。data 是根对象 $，通常用 Input{...}.Data() 或 Request(body, header, query) 构造。
//
// 执行分两步：先按书写顺序执行顶层的 set 和 validate 并收集全部校验失败项，
// 有失败项时返回 ValidationErrors，不渲染 SQL；全部通过后渲染 SQL。
// 其他执行期错误的类型为 *ExecError。
func (t *Template) Exec(data map[string]any) (*Result, error) {
	c := newExecCtx(t, data)
	initial := c.snapshotVars()
	verrs, err := c.runValidation()
	if err != nil {
		return nil, err
	}
	if len(verrs) > 0 {
		return nil, verrs
	}
	// 渲染时会按顺序重新执行全部 set，这里先还原变量，
	// 保证每条 set 在最终结果里只生效一次。
	c.restoreVars(initial)
	if err := c.render(t.nodes); err != nil {
		return nil, err
	}
	return &Result{SQL: c.sb.String(), Args: c.args}, nil
}

// Validate 只执行顶层的 set 和 validate，返回全部校验失败项，不渲染 SQL。
func (t *Template) Validate(data map[string]any) (ValidationErrors, error) {
	c := newExecCtx(t, data)
	return c.runValidation()
}
