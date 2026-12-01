package drusql

import "strings"

// 本文件提供模板的元信息：模板读取了哪些字段、各自的校验规则。
// 这些信息只来自模板本身，不需要执行，主要用于生成接口文档（如 Swagger）
// 和把校验规则共享给前端。

// RuleInfo 是一条校验规则。max:100 对应 {Name: "max", Args: ["100"]}。
type RuleInfo struct {
	Name string   `json:"name"`
	Args []string `json:"args,omitempty"`
}

// ValidationInfo 描述模板里的一条 validate。
type ValidationInfo struct {
	// Field 是 validate 的路径，如 $.request.body.users[*].user_id。
	Field string     `json:"field"`
	Rules []RuleInfo `json:"rules"`
	// Message 在 message 是固定文字时就是这段文字；
	// 是 t("key") 这类表达式时是表达式的原文，此时 MessageIsExpr 为 true。
	Message       string `json:"message"`
	MessageIsExpr bool   `json:"messageIsExpr"`
	// Desc 是 validate 的 desc 属性，字段的说明文字。
	Desc string `json:"desc,omitempty"`
}

// FieldInfo 描述模板读取的一个字段。
type FieldInfo struct {
	// Path 是完整路径，循环变量已还原，如 $.request.body.users[*].user_id。
	Path string `json:"path"`
	// In 是字段的来源：body、query、header、pathParams、session、system，
	// 其他根数据则是它的根名（如 lang）。
	In string `json:"in"`
	// Name 是去掉来源前缀后的名字，如 users[*].user_id、x-lang。
	Name string `json:"name"`
	// Type 是推断出的类型：string、integer、number、boolean、array、object；
	// 无法推断时为空。优先取 validate 的类型规则，其次看字段在模板里的用法。
	Type string `json:"type,omitempty"`
	// Format 目前只有 date（来自 date 规则）。
	Format string `json:"format,omitempty"`
	// Required 表示该字段有 required 规则。
	Required bool `json:"required"`
	// Desc 是该字段 validate 上的 desc 属性。
	Desc string `json:"desc,omitempty"`
	// Rules 是该字段全部 validate 的规则，按书写顺序。
	Rules []RuleInfo `json:"rules,omitempty"`
}

func ruleInfos(rules []rule) []RuleInfo {
	out := make([]RuleInfo, len(rules))
	for i, r := range rules {
		out[i] = RuleInfo{Name: r.name, Args: append([]string(nil), r.args...)}
	}
	return out
}

// Validations 返回模板里的全部 validate，按书写顺序。
func (t *Template) Validations() []ValidationInfo {
	out := []ValidationInfo{}
	for _, n := range t.nodes {
		v, ok := n.(*validateNode)
		if !ok {
			continue
		}
		path, _ := resolvePath(v.path, nil)
		info := ValidationInfo{Field: path, Rules: ruleInfos(v.rules), Desc: v.desc}
		if lit, ok := v.msg.(*litExpr); ok {
			if s, ok := lit.val.(string); ok {
				info.Message = s
			} else {
				info.Message, info.MessageIsExpr = v.msgSrc, true
			}
		} else if v.msg != nil {
			info.Message, info.MessageIsExpr = v.msgSrc, true
		}
		out = append(out, info)
	}
	return out
}

// Fields 返回模板读取的全部字段，按首次出现的顺序，去重。
//
//   - 包括值占位符、if 条件、for、set 右侧和 validate 里出现的路径；
//     set 写入的目标不算读取。
//   - 循环变量会还原成完整路径：for v in $.request.body.users 里的 $v.type
//     列为 $.request.body.users[*].type。
//   - 不做过滤。只需要请求参数时，按 In 为 body、query、header、pathParams 筛选。
func (t *Template) Fields() []FieldInfo {
	c := &fieldCollector{index: map[string]int{}}
	c.walk(t.nodes, nil)
	for i := range c.fields {
		f := &c.fields[i]
		f.In, f.Name = splitFieldPath(f.Path)
		if f.Type == "" {
			f.Type = c.hints[f.Path]
		}
		if f.Type == "" {
			// 没有规则和用法可依据时，看它有没有子字段
			for _, other := range c.fields {
				if strings.HasPrefix(other.Path, f.Path+"[") {
					f.Type = "array"
					break
				}
				if strings.HasPrefix(other.Path, f.Path+".") {
					f.Type = "object"
					break
				}
			}
		}
	}
	if c.fields == nil {
		return []FieldInfo{}
	}
	return c.fields
}

type fieldCollector struct {
	fields []FieldInfo
	index  map[string]int    // 路径 -> fields 下标
	hints  map[string]string // 路径 -> 从用法推断的类型
}

func (c *fieldCollector) field(path string) *FieldInfo {
	if i, ok := c.index[path]; ok {
		return &c.fields[i]
	}
	c.index[path] = len(c.fields)
	c.fields = append(c.fields, FieldInfo{Path: path})
	return &c.fields[len(c.fields)-1]
}

func (c *fieldCollector) hint(path, typ string) {
	if typ == "" {
		return
	}
	if c.hints == nil {
		c.hints = map[string]string{}
	}
	if _, ok := c.hints[path]; !ok {
		c.hints[path] = typ
	}
}

// scope 把循环变量名映射到它代表的完整路径；无法还原的变量映射为空串。
type fieldScope map[string]string

func (c *fieldCollector) walk(nodes []node, scope fieldScope) {
	for _, n := range nodes {
		switch x := n.(type) {
		case *valueNode:
			c.expr(x.x, scope, "")
		case *ifNode:
			for _, b := range x.branches {
				c.expr(b.cond, scope, "")
				c.walk(b.body, scope)
			}
			c.walk(x.elseBody, scope)
		case *forNode:
			c.expr(x.x, scope, "array")
			inner := fieldScope{}
			for k, v := range scope {
				inner[k] = v
			}
			inner[x.varName] = ""
			if base, ok := loopSource(x.x, scope); ok {
				inner[x.varName] = base + "[*]"
			}
			c.walk(x.body, inner)
		case *setNode:
			c.expr(x.x, scope, "")
		case *validateNode:
			path, ok := resolvePath(x.path, scope)
			if !ok {
				continue
			}
			f := c.field(path)
			f.Rules = append(f.Rules, ruleInfos(x.rules)...)
			if f.Desc == "" {
				f.Desc = x.desc
			}
			for _, r := range x.rules {
				switch r.name {
				case "required":
					f.Required = true
				case "string", "array":
					if f.Type == "" {
						f.Type = r.name
					}
				case "int":
					if f.Type == "" {
						f.Type = "integer"
					}
				case "numeric":
					if f.Type == "" {
						f.Type = "number"
					}
				case "bool":
					if f.Type == "" {
						f.Type = "boolean"
					}
				case "date":
					if f.Type == "" {
						f.Type, f.Format = "string", "date"
					}
				}
			}
		}
	}
}

// funcTypeHints 是“函数的第一个参数通常是什么类型”。
// default 不改变类型，只是把提示继续往里传。
var funcTypeHints = map[string]string{
	"int": "integer", "float": "number", "bool": "boolean",
	"string": "string", "trim": "string", "lower": "string", "upper": "string",
	"like": "string", "likeLeft": "string", "likeRight": "string",
	"join": "array", "default": "",
}

// expr 收集表达式里读取的路径。hint 是外层用法对类型的提示。
func (c *fieldCollector) expr(x expr, scope fieldScope, hint string) {
	switch e := x.(type) {
	case *pathRef:
		if path, ok := resolvePath(e.p, scope); ok {
			c.field(path)
			c.hint(path, hint)
		}
	case *unaryExpr:
		c.expr(e.x, scope, "")
	case *binaryExpr:
		c.expr(e.l, scope, "")
		c.expr(e.r, scope, "")
	case *arrayExpr:
		for _, it := range e.items {
			c.expr(it, scope, "")
		}
	case *objectExpr:
		for _, it := range e.vals {
			c.expr(it, scope, "")
		}
	case *callExpr:
		for i, a := range e.args {
			h := ""
			if i == 0 {
				// 最外层的转换说了算：$.x|trim|int 是 integer
				h = hint
				if own, known := funcTypeHints[e.name]; known && h == "" {
					h = own
				}
				if _, known := funcTypeHints[e.name]; !known {
					h = ""
				}
			}
			c.expr(a, scope, h)
		}
	}
}

// loopSource 找出 for 遍历的那个路径：直接是路径，或者是 路径|default(...)。
func loopSource(x expr, scope fieldScope) (string, bool) {
	switch e := x.(type) {
	case *pathRef:
		return resolvePath(e.p, scope)
	case *callExpr:
		if e.name == "default" && len(e.args) > 0 {
			return loopSource(e.args[0], scope)
		}
	}
	return "", false
}

// resolvePath 把路径表达式还原成从 $ 开始的完整路径文本。
// 以无法还原的循环变量开头的路径返回 false。
func resolvePath(pe *pathExpr, scope fieldScope) (string, bool) {
	if pe.relative {
		return "", false
	}
	base := "$"
	if pe.local != "" {
		b := scope[pe.local]
		if b == "" {
			return "", false
		}
		base = b
	}
	simple := true
	for _, seg := range pe.segs {
		if seg.descendant || len(seg.selectors) != 1 {
			simple = false
			break
		}
		switch seg.selectors[0].kind {
		case selName, selIndex, selWildcard:
		default:
			simple = false
		}
	}
	if !simple {
		// 含切片、过滤或 .. 的路径按模板里的写法原样返回
		return base + pe.src[len("$"+pe.local):], true
	}
	out := base
	for _, seg := range pe.segs {
		sel := seg.selectors[0]
		switch sel.kind {
		case selName:
			out = childPath(out, sel.name)
		case selIndex:
			out = indexPath(out, sel.index)
		case selWildcard:
			out += "[*]"
		}
	}
	return out, true
}

// takeSegment 取出路径开头的一段（.name 或 ['name']），返回名字和剩余部分。
func takeSegment(s string) (name, rest string, ok bool) {
	if strings.HasPrefix(s, "['") {
		if end := strings.Index(s, "']"); end > 0 {
			return strings.ReplaceAll(s[2:end], "\\'", "'"), s[end+2:], true
		}
		return "", s, false
	}
	if strings.HasPrefix(s, ".") && len(s) > 1 && isIdentStart(s[1]) {
		i := 1
		for i < len(s) && isIdentChar(s[i]) {
			i++
		}
		return s[1:i], s[i:], true
	}
	return "", s, false
}

// splitFieldPath 把完整路径拆成来源和名字：
//
//	$.request.body.users[*].user_id -> body, users[*].user_id
//	$.request.header['x-lang']      -> header, x-lang
//	$.session.user_id               -> session, user_id
func splitFieldPath(path string) (in, name string) {
	rest := strings.TrimPrefix(path, "$")
	root, rest, ok := takeSegment(rest)
	if !ok {
		return "", strings.TrimPrefix(rest, ".")
	}
	in = root
	if root == "request" {
		part, after, ok := takeSegment(rest)
		if !ok {
			return "request", strings.TrimPrefix(rest, ".")
		}
		in, rest = part, after
	}
	if first, after, ok := takeSegment(rest); ok {
		return in, first + after
	}
	return in, rest
}
