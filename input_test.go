package drusql

import (
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestInputNamespaces(t *testing.T) {
	q, _ := url.ParseQuery("page=2")
	in := Input{
		Body:       map[string]any{"name": "n"},
		Query:      QueryValues(q),
		Header:     map[string]any{"lang": "zh"},
		PathParams: map[string]any{"id": "7"},
		Session:    map[string]any{"user_id": 100, "tenant_id": 9, "roles": []string{"admin", "ops"}},
		System:     map[string]any{"now": "2026-12-01 12:00:00", "today": "2026-12-01"},
		Vars:       map[string]any{"cfg": map[string]any{"page_size": 20}},
	}
	tpl := `update orders
set name = {{$.request.body.name}}, updated_at = {{$.system.now}}, updated_by = {{$.session.user_id}}
where id = {{$.request.pathParams.id|int}}
  and tenant_id = {{$.session.tenant_id}}
  and lang = {{$.request.header.lang}}
  and day = {{$.system.today}}
  and role in ({{$.session.roles|join(",")}})
limit {{$.cfg.page_size}} offset {{($.request.query.page|int - 1) * $.cfg.page_size}}`
	res := run(t, MySQL, tpl, in.Data())
	wantSQL(t, res, `update orders set name = ?, updated_at = ?, updated_by = ?
		where id = ? and tenant_id = ? and lang = ? and day = ? and role in (?,?) limit ? offset ?`,
		"n", "2026-12-01 12:00:00", int64(100), int64(7), int64(9), "zh", "2026-12-01", "admin", "ops", int64(20), int64(20))
}

func TestSessionAndSystemAreReadOnly(t *testing.T) {
	parseErr(t, `{{set $.session.user_id = 1}}`, "$.session is read-only")
	parseErr(t, `{{set $.session = {"user_id": 1}}}`, "$.session is read-only")
	parseErr(t, `{{set $.system.now = "x"}}`, "$.system is read-only")
	parseErr(t, `{{set $.request.pathParams.id = 1}}`, "$.request is read-only")
	// 其他根数据仍然可写
	res := run(t, MySQL, `{{set $.cfg.size = 5}}{{$.cfg.size}}`, Input{Vars: map[string]any{"cfg": map[string]any{"size": 1}}}.Data())
	wantSQL(t, res, `?`, int64(5))
}

func TestMissingSessionFailsClosed(t *testing.T) {
	// 没有传 session 时，行级权限条件报错而不是被悄悄跳过
	tp := New(MySQL).MustParse(`select * from orders where user_id = {{$.session.user_id}}`)
	_, err := tp.Exec(Input{Body: map[string]any{}}.Data())
	var ee *ExecError
	if !errors.As(err, &ee) || !strings.Contains(err.Error(), "undefined") {
		t.Fatalf("expected an undefined ExecError, got %v", err)
	}
	// Request() 构造的数据同样如此
	if _, err := tp.Exec(Request(map[string]any{}, nil)); err == nil {
		t.Fatal("expected an error")
	}
	// 客户端在 body 里伪造 session 不起作用
	_, err = tp.Exec(Input{Body: map[string]any{"session": map[string]any{"user_id": 1}}}.Data())
	if err == nil {
		t.Fatal("a session inside the request body must not count")
	}
}

func TestInputDataShape(t *testing.T) {
	// 没有传的字段不出现；Vars 里的保留键被忽略
	got := Input{
		Body: map[string]any{"a": 1},
		Vars: map[string]any{
			"lang":    "x",
			"request": "ignored",
			"session": map[string]any{"user_id": 1},
			"system":  "ignored",
		},
	}.Data()
	want := map[string]any{
		"lang":    "x",
		"request": map[string]any{"body": map[string]any{"a": 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
	empty := Input{}.Data()
	if !reflect.DeepEqual(empty, map[string]any{"request": map[string]any{}}) {
		t.Errorf("got %#v", empty)
	}
	res := run(t, MySQL, `{{if isDefined($.session.user_id) or isDefined($.system.now) or isDefined($.request.pathParams.id)}}yes{{else}}no{{/if}}`, empty)
	if res.SQL != "no" {
		t.Errorf("got %q", res.SQL)
	}
}

func TestSessionSurvivesLoopWithSet(t *testing.T) {
	// 循环内有 set 时会快照并还原变量，只读命名空间不受影响
	in := Input{
		Body:    map[string]any{"ids": []int{1, 2}},
		Session: map[string]any{"user_id": 100},
	}
	tpl := `{{set $.n = 0}}{{for id in $.request.body.ids sep ","}}{{set $.n = $id}}({{$id}}, {{$.session.user_id}}){{/for}} {{$.n}} {{$.session.user_id}}`
	res := run(t, MySQL, tpl, in.Data())
	wantSQL(t, res, `(?, ?) , (?, ?) ? ?`, int64(1), int64(100), int64(2), int64(100), int64(0), int64(100))
}

func TestValidateSessionAndPathParams(t *testing.T) {
	tp := New(MySQL).MustParse(`{{validate $.request.pathParams.id rule="required|int|min:1" message="id 不合法"}}
{{validate $.session.user_id rule="required" message="未登录"}}
select 1`)
	ve, err := tp.Validate(Input{PathParams: map[string]any{"id": "abc"}}.Data())
	if err != nil {
		t.Fatal(err)
	}
	want := ValidationErrors{
		{Field: "$.request.pathParams.id", Rule: "int", Message: "id 不合法"},
		{Field: "$.session.user_id", Rule: "required", Message: "未登录"},
	}
	if !reflect.DeepEqual(ve, want) {
		t.Errorf("got %#v", ve)
	}
}
