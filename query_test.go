package drusql

import (
	"errors"
	"net/url"
	"reflect"
	"testing"
)

func TestRequestQuery(t *testing.T) {
	q, _ := url.ParseQuery("id=5&kw=+to%25m+&ids[]=1&ids[]=2&tag=a&tag=b&one[]=9&sort=name")
	data := Request(map[string]any{"name": "n"}, map[string]any{"lang": "zh"}, QueryValues(q))

	tpl := `select * from t where 1=1
{{if notIsEmpty($.request.query.id)}} and id = {{$.request.query.id|int}} {{/if}}
{{if $.request.query.id > 3}} and big = 1 {{/if}}
{{if notIsEmpty($.request.query.kw)}} and name like {{$.request.query.kw|trim|like}} escape '!' {{/if}}
{{if notIsEmpty($.request.query.ids)}} and id in ({{$.request.query.ids|join(",")}}) {{/if}}
{{if notIsEmpty($.request.query.tag)}} and tag in ({{$.request.query.tag|join(",")}}) {{/if}}
{{if notIsEmpty($.request.query.one)}} and one in ({{$.request.query.one|join(",")}}) {{/if}}
{{if notIsEmpty($.request.query.missing)}} and never = 1 {{/if}}
and body_name = {{$.request.body.name}} and lang = {{$.request.header.lang}}
order by {{$.request.query.sort|default("id")|ident("id,name")}}`
	res := run(t, PostgreSQL, tpl, data)
	wantSQL(t, res, `select * from t where 1=1 and id = $1 and big = 1 and name like $2 escape '!'
		and id in ($3,$4) and tag in ($5,$6) and one in ($7)
		and body_name = $8 and lang = $9 order by name`,
		int64(5), "%to!%m%", "1", "2", "a", "b", "9", "n", "zh")
}

func TestRequestWithoutQuery(t *testing.T) {
	// 两个参数的旧写法仍然可用；$.request.query.xxx 是 undefined，不报错
	for _, data := range []map[string]any{
		Request(map[string]any{}, nil),
		Request(map[string]any{}, nil, nil),
	} {
		res := run(t, MySQL, `{{if isDefined($.request.query.id)}}yes{{else}}no{{/if}} {{$.request.query.page|default(1)|int}}`, data)
		wantSQL(t, res, `no ?`, int64(1))
	}
}

func TestValidateQuery(t *testing.T) {
	tp := New(MySQL).MustParse(`{{validate $.request.query.page rule="required|int|min:1" message="page 必须 >= 1"}}
{{validate $.request.query.size rule="int|between:1,100" message="size 必须在 1-100 之间"}}
select * from t limit {{$.request.query.size|default(20)|int}} offset {{($.request.query.page|int - 1) * ($.request.query.size|default(20)|int)}}`)

	q, _ := url.ParseQuery("page=0&size=500")
	_, err := tp.Exec(Request(nil, nil, QueryValues(q)))
	var ve ValidationErrors
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationErrors, got %v", err)
	}
	want := ValidationErrors{
		{Field: "$.request.query.page", Rule: "min", Message: "page 必须 >= 1"},
		{Field: "$.request.query.size", Rule: "between", Message: "size 必须在 1-100 之间"},
	}
	if !reflect.DeepEqual(ve, want) {
		t.Errorf("got %#v", ve)
	}

	q, _ = url.ParseQuery("page=3&size=10")
	res, err := tp.Exec(Request(nil, nil, QueryValues(q)))
	if err != nil {
		t.Fatal(err)
	}
	wantSQL(t, res, `select * from t limit ? offset ?`, int64(10), int64(20))
}

func TestQueryIsReadOnly(t *testing.T) {
	parseErr(t, `{{set $.request.query.id = 1}}`, "read-only")
}

func TestQueryValues(t *testing.T) {
	got := QueryValues(url.Values{
		"a":     {"1"},
		"b":     {"1", "2"},
		"c[]":   {"1"},
		"d":     {"x"},
		"d[]":   {"y", "z"},
		"empty": {},
		"blank": {""},
		"[]":    {"odd"},
	})
	want := map[string]any{
		"a":     "1",
		"b":     []any{"1", "2"},
		"c":     []any{"1"},
		"d":     []any{"y", "z"},
		"empty": "",
		"blank": "",
		"[]":    "odd",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
	if len(QueryValues(nil)) != 0 {
		t.Error("nil input must give an empty map")
	}
}

func TestRawQueryValuesWithoutHelper(t *testing.T) {
	// 不经过 QueryValues 直接传 url.Values：每个参数都是数组，用下标取值
	q, _ := url.ParseQuery("id=5")
	res := run(t, MySQL, `{{$.request.query.id[0]|int}}`, Request(nil, nil, q))
	wantSQL(t, res, `?`, int64(5))
}
