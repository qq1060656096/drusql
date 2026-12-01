package drusql

import (
	"encoding/json"
	"reflect"
	"testing"
)

const fieldsTemplate = `{{set $.lang.current = $.request.header['x-lang']|default("en")}}
{{validate $.request.pathParams.id rule="required|int|min:1" message="id 不合法" desc="订单 id"}}
{{validate $.request.body.name rule="required|string|max:100" message=t("name_required") desc="订单名称"}}
{{validate $.request.body.name rule="regex:^[a-z|A-Z]+$" message="名称只能是字母"}}
{{validate $.request.body.users rule="array|between:1,100" message="1-100 个用户" desc="用户列表"}}
{{validate $.request.body.users[*].user_id rule="required|integer" message="用户 id 必填"}}
{{validate $.request.body.users[*].type rule="in:1,2,3" message="类型不合法" desc="用户类型"}}
{{validate $.request.query.day rule="date" message="日期不合法"}}
{{validate $.request.body.price rule="numeric|min:0" message="价格不合法"}}
{{validate $.request.body.enabled rule="boolean"}}

update orders set name = {{$.request.body.name}}, updated_by = {{$.session.user_id}}, updated_at = {{$.system.now}}
where id = {{$.request.pathParams.id|int}}
  and tenant_id = {{$.session.tenant_id}}
{{if notIsEmpty($.request.query.kw)}} and title like {{$.request.query.kw|trim|like}} escape '!' {{/if}}
{{if notIsEmpty($.request.query.ids)}} and id in ({{$.request.query.ids|join(",")}}) {{/if}}
{{if $.request.query.page|default(1)|int > 1}} and paged = 1 {{/if}}
{{for u in $.request.body.users sep "or"}}
  (user_id = {{$u.user_id}} and type = {{$u.type}} and tag in ({{for g in $u.tags sep ","}}{{$g.name}}{{/for}}))
{{/for}}
{{for n in [1, 2] sep ","}}{{$n}}{{/for}}
order by {{$.request.query.sort|default("id")|ident("id,name")}}
limit {{$.cfg.page_size}}`

func TestFields(t *testing.T) {
	tp := New(MySQL).MustParse(fieldsTemplate)
	got := tp.Fields()
	want := []FieldInfo{
		{Path: "$.request.header['x-lang']", In: "header", Name: "x-lang"},
		{Path: "$.request.pathParams.id", In: "pathParams", Name: "id", Type: "integer", Required: true, Desc: "订单 id",
			Rules: []RuleInfo{{Name: "required"}, {Name: "int"}, {Name: "min", Args: []string{"1"}}}},
		{Path: "$.request.body.name", In: "body", Name: "name", Type: "string", Required: true, Desc: "订单名称",
			Rules: []RuleInfo{{Name: "required"}, {Name: "string"}, {Name: "max", Args: []string{"100"}},
				{Name: "regex", Args: []string{"^[a-z|A-Z]+$"}}}},
		{Path: "$.request.body.users", In: "body", Name: "users", Type: "array", Desc: "用户列表",
			Rules: []RuleInfo{{Name: "array"}, {Name: "between", Args: []string{"1", "100"}}}},
		{Path: "$.request.body.users[*].user_id", In: "body", Name: "users[*].user_id", Type: "integer", Required: true,
			Rules: []RuleInfo{{Name: "required"}, {Name: "int"}}},
		{Path: "$.request.body.users[*].type", In: "body", Name: "users[*].type", Desc: "用户类型",
			Rules: []RuleInfo{{Name: "in", Args: []string{"1", "2", "3"}}}},
		{Path: "$.request.query.day", In: "query", Name: "day", Type: "string", Format: "date",
			Rules: []RuleInfo{{Name: "date"}}},
		{Path: "$.request.body.price", In: "body", Name: "price", Type: "number",
			Rules: []RuleInfo{{Name: "numeric"}, {Name: "min", Args: []string{"0"}}}},
		{Path: "$.request.body.enabled", In: "body", Name: "enabled", Type: "boolean",
			Rules: []RuleInfo{{Name: "bool"}}},
		{Path: "$.session.user_id", In: "session", Name: "user_id"},
		{Path: "$.system.now", In: "system", Name: "now"},
		{Path: "$.session.tenant_id", In: "session", Name: "tenant_id"},
		{Path: "$.request.query.kw", In: "query", Name: "kw", Type: "string"},
		{Path: "$.request.query.ids", In: "query", Name: "ids", Type: "array"},
		{Path: "$.request.query.page", In: "query", Name: "page", Type: "integer"},
		{Path: "$.request.body.users[*].tags", In: "body", Name: "users[*].tags", Type: "array"},
		{Path: "$.request.body.users[*].tags[*].name", In: "body", Name: "users[*].tags[*].name"},
		{Path: "$.request.query.sort", In: "query", Name: "sort"},
		{Path: "$.cfg.page_size", In: "cfg", Name: "page_size"},
	}
	if !reflect.DeepEqual(got, want) {
		for i := 0; i < len(got) || i < len(want); i++ {
			var g, w any
			if i < len(got) {
				g = got[i]
			}
			if i < len(want) {
				w = want[i]
			}
			if !reflect.DeepEqual(g, w) {
				t.Errorf("field %d\n got  %+v\n want %+v", i, g, w)
			}
		}
	}
}

func TestFieldsFilterByRequest(t *testing.T) {
	// 只要请求参数时按 In 筛选
	tp := New(MySQL).MustParse(fieldsTemplate)
	count := map[string]int{}
	for _, f := range tp.Fields() {
		count[f.In]++
	}
	want := map[string]int{"header": 1, "pathParams": 1, "body": 8, "query": 5, "session": 2, "system": 1, "cfg": 1}
	if !reflect.DeepEqual(count, want) {
		t.Errorf("got %v", count)
	}
}

func TestFieldsEdgeCases(t *testing.T) {
	paths := func(tpl string) []string {
		t.Helper()
		var out []string
		for _, f := range New(MySQL).MustParse(tpl).Fields() {
			out = append(out, f.Path+":"+f.Type)
		}
		return out
	}
	cases := []struct {
		tpl  string
		want []string
	}{
		{`select 1`, nil},
		// set 的目标不算读取，右侧的路径算
		{`{{set $.a.b = $.request.body.x}}`, []string{"$.request.body.x:"}},
		// 重复出现只列一次
		{`{{$.request.body.x}} {{$.request.body.x}} {{$.request.body["x"]}}`, []string{"$.request.body.x:"}},
		// 最外层的转换决定类型
		{`{{$.request.body.a|trim|int}} {{$.request.body.b|int|string}} {{$.request.body.c|float}} {{$.request.body.d|bool}}`,
			[]string{"$.request.body.a:integer", "$.request.body.b:string", "$.request.body.c:number", "$.request.body.d:boolean"}},
		// 不认识的函数不提供类型
		{`{{$.request.body.a|length}} {{if isEmpty($.request.body.b)}}x{{/if}}`,
			[]string{"$.request.body.a:", "$.request.body.b:"}},
		// 遍历 路径|default([]) 也能还原循环变量
		{`{{for v in $.request.body.list|default([])}}{{$v.id}}{{/for}}`,
			[]string{"$.request.body.list:array", "$.request.body.list[*].id:"}},
		// 遍历的元素本身
		{`{{for id in $.request.query.ids}}{{$id|int}}{{/for}}`,
			[]string{"$.request.query.ids:array", "$.request.query.ids[*]:integer"}},
		// 有子字段的父字段：数组或对象
		{`{{$.request.body.addr}} {{$.request.body.addr.city}} {{$.request.body.rows}} {{$.request.body.rows[0].id}}`,
			[]string{"$.request.body.addr:object", "$.request.body.addr.city:", "$.request.body.rows:array", "$.request.body.rows[0].id:"}},
		// 含过滤、切片的路径按原样返回
		{`{{$.request.body.users[?@.type == 1].id|join(",")}} {{$.request.body.ids[0:2]|join(",")}}`,
			[]string{"$.request.body.users[?@.type == 1].id:array", "$.request.body.ids[0:2]:array"}},
		// 整个请求体是数组
		{`{{$.request.body[*].id|join(",")}}`, []string{"$.request.body[*].id:array"}},
	}
	for _, c := range cases {
		if got := paths(c.tpl); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s\n got  %v\n want %v", c.tpl, got, c.want)
		}
	}

	in, name := splitFieldPath("$.request.body[*].id")
	if in != "body" || name != "[*].id" {
		t.Errorf("got %q %q", in, name)
	}
	in, name = splitFieldPath("$.request.body")
	if in != "body" || name != "" {
		t.Errorf("got %q %q", in, name)
	}
}

func TestValidations(t *testing.T) {
	tp := New(MySQL).MustParse(fieldsTemplate)
	got := tp.Validations()
	if len(got) != 9 {
		t.Fatalf("got %d validations", len(got))
	}
	want0 := ValidationInfo{
		Field:   "$.request.pathParams.id",
		Rules:   []RuleInfo{{Name: "required"}, {Name: "int"}, {Name: "min", Args: []string{"1"}}},
		Message: "id 不合法",
		Desc:    "订单 id",
	}
	if !reflect.DeepEqual(got[0], want0) {
		t.Errorf("got %+v", got[0])
	}
	// message 是表达式时返回原文
	want1 := ValidationInfo{
		Field:         "$.request.body.name",
		Rules:         []RuleInfo{{Name: "required"}, {Name: "string"}, {Name: "max", Args: []string{"100"}}},
		Message:       `t("name_required")`,
		MessageIsExpr: true,
		Desc:          "订单名称",
	}
	if !reflect.DeepEqual(got[1], want1) {
		t.Errorf("got %+v", got[1])
	}
	// 没写 message
	if last := got[8]; last.Field != "$.request.body.enabled" || last.Message != "" || last.MessageIsExpr {
		t.Errorf("got %+v", last)
	}

	// 可以直接序列化成 JSON 给前端
	out, err := json.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	wantJSON := `{"field":"$.request.pathParams.id","rules":[{"name":"required"},{"name":"int"},{"name":"min","args":["1"]}],"message":"id 不合法","messageIsExpr":false,"desc":"订单 id"}`
	if string(out) != wantJSON {
		t.Errorf("json: %s", out)
	}

	if v := New(MySQL).MustParse(`select 1`).Validations(); v == nil || len(v) != 0 {
		t.Errorf("no validate must give an empty, non-nil slice: %#v", v)
	}
}

func TestValidationMessageSource(t *testing.T) {
	cases := map[string]string{
		`{{validate $.request.body.a rule="required" message=t("k") desc="d"}}`:                    `t("k")`,
		`{{validate $.request.body.a message="x" ~ $.request.body.b rule="required"}}`:             `"x" ~ $.request.body.b`,
		`{{validate $.request.body.a rule="required" message = t("k")   }}`:                        `t("k")`,
		"{{validate $.request.body.a rule=\"required\"\n  message=t(\"long_key\")\n  desc=\"d\"}}": `t("long_key")`,
	}
	for tpl, want := range cases {
		v := New(MySQL).MustParse(tpl).Validations()
		if len(v) != 1 || v[0].Message != want || !v[0].MessageIsExpr {
			t.Errorf("%s\n got %+v", tpl, v)
		}
	}
}

func TestDescAttribute(t *testing.T) {
	// desc 只用于文档，不影响校验和执行
	tp := New(MySQL).MustParse(`{{validate $.request.body.name rule="required" message="请填写名称" desc="用户名"}}select {{$.request.body.name}}`)
	_, err := tp.Exec(req(t, `{}`))
	want := ValidationErrors{{Field: "$.request.body.name", Rule: "required", Message: "请填写名称"}}
	if !reflect.DeepEqual(err, want) {
		t.Errorf("got %#v", err)
	}
	res := run(t, MySQL, `{{validate $.request.body.name rule="required" desc="用户名"}}select {{$.request.body.name}}`, req(t, `{"name": "n"}`))
	wantSQL(t, res, `select ?`, "n")

	parseErr(t, `{{validate $.request.body.name rule="required" desc=t("k")}}`, "desc must be a string literal")
	parseErr(t, `{{validate $.request.body.name rule="required" label="x"}}`, "unknown validate attribute")
}
