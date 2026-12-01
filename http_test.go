package drusql

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func newReq(method, target, contentType, body string) *http.Request {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, target, rd)
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	return r
}

func TestInputFromHTTP(t *testing.T) {
	r := newReq("POST", "/orders/7?page=2&ids[]=1&ids[]=2&kw=tom", "application/json; charset=utf-8",
		`{"status": "paid", "amount": 12.5, "big": 9007199254740993}`)
	r.Header.Set("X-Lang", "zh")
	r.Header.Set("Authorization", "Bearer abc")
	r.Header.Add("X-Multi", "first")
	r.Header.Add("X-Multi", "second")

	in, err := InputFromHTTP(r)
	if err != nil {
		t.Fatal(err)
	}
	wantQuery := map[string]any{"page": "2", "ids": []any{"1", "2"}, "kw": "tom"}
	if !reflect.DeepEqual(in.Query, wantQuery) {
		t.Errorf("query: %#v", in.Query)
	}
	wantHeader := map[string]any{
		"content-type":  "application/json; charset=utf-8",
		"x-lang":        "zh",
		"authorization": "Bearer abc",
		"x-multi":       "first",
	}
	if !reflect.DeepEqual(in.Header, wantHeader) {
		t.Errorf("header: %#v", in.Header)
	}
	if in.PathParams != nil || in.Session != nil || in.System != nil || in.Vars != nil {
		t.Errorf("fields the request cannot provide must stay empty: %#v", in)
	}

	// 接着填其余字段，然后执行模板
	in.PathParams = map[string]any{"id": "7"}
	in.Session = map[string]any{"user_id": 100}
	tpl := `update orders set status = {{$.request.body.status}}, amount = {{$.request.body.amount}}, big = {{$.request.body.big}}
where id = {{$.request.pathParams.id|int}} and user_id = {{$.session.user_id}}
  and lang = {{$.request.header['x-lang']}} and token = {{$.request.header.authorization}}
  and page = {{$.request.query.page|int}} and id in ({{$.request.query.ids|join(",")}})`
	res := run(t, MySQL, tpl, in.Data())
	wantSQL(t, res, `update orders set status = ?, amount = ?, big = ? where id = ? and user_id = ?
		and lang = ? and token = ? and page = ? and id in (?,?)`,
		"paid", 12.5, int64(9007199254740993), int64(7), int64(100), "zh", "Bearer abc", int64(2), "1", "2")
}

func TestInputFromHTTPBodyCanBeReadAgain(t *testing.T) {
	const payload = `{"a": 1}`
	r := newReq("POST", "/", "application/json", payload)
	if _, err := InputFromHTTP(r); err != nil {
		t.Fatal(err)
	}
	again, err := io.ReadAll(r.Body)
	if err != nil || string(again) != payload {
		t.Errorf("body after InputFromHTTP: %q, %v", again, err)
	}
	if err := r.Body.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestInputFromHTTPEmptyBody(t *testing.T) {
	for _, r := range []*http.Request{
		newReq("GET", "/list?page=1", "", ""),
		newReq("POST", "/", "application/json", ""),
		newReq("POST", "/", "application/json", "  \n "),
	} {
		in, err := InputFromHTTP(r)
		if err != nil {
			t.Fatalf("%s: %v", r.Method, err)
		}
		if in.Body != nil {
			t.Errorf("empty body must stay nil, got %#v", in.Body)
		}
		// 空请求体时 $.request.body.xxx 是 undefined，不报错
		res := run(t, MySQL, `{{if isDefined($.request.body.id)}}yes{{else}}no{{/if}}`, in.Data())
		if res.SQL != "no" {
			t.Errorf("got %q", res.SQL)
		}
	}
}

func TestInputFromHTTPContentTypes(t *testing.T) {
	cases := []struct {
		ct     string
		body   string
		parsed bool
	}{
		{"", `{"a": 1}`, true},
		{"application/json", `{"a": 1}`, true},
		{"APPLICATION/JSON; charset=UTF-8", `{"a": 1}`, true},
		{"application/merge-patch+json", `{"a": 1}`, true},
		{"application/x-www-form-urlencoded", `a=1`, false},
		{"multipart/form-data; boundary=x", `--x--`, false},
		{"text/plain", `{"a": 1}`, false},
		{"not a media type;;", `{"a": 1}`, false},
	}
	for _, c := range cases {
		r := newReq("POST", "/", c.ct, c.body)
		in, err := InputFromHTTP(r)
		if err != nil {
			t.Errorf("%q: %v", c.ct, err)
			continue
		}
		if (in.Body != nil) != c.parsed {
			t.Errorf("%q: body = %#v, want parsed=%v", c.ct, in.Body, c.parsed)
		}
		// 无论是否解析，请求体都还能完整读出
		rest, _ := io.ReadAll(r.Body)
		if string(rest) != c.body {
			t.Errorf("%q: body left as %q", c.ct, rest)
		}
	}
}

func TestInputFromHTTPNonObjectJSON(t *testing.T) {
	r := newReq("POST", "/", "application/json", `[{"id": 1}, {"id": 2}]`)
	in, err := InputFromHTTP(r)
	if err != nil {
		t.Fatal(err)
	}
	res := run(t, MySQL, `{{$.request.body[*].id|join(",")}}`, in.Data())
	wantSQL(t, res, `?,?`, int64(1), int64(2))
}

func TestInputFromHTTPInvalidJSON(t *testing.T) {
	for _, body := range []string{`{"a": `, `{"a": 1} trailing`, `{"a": 1}{"b": 2}`, `not json`} {
		r := newReq("POST", "/", "application/json", body)
		_, err := InputFromHTTP(r)
		var de *BodyDecodeError
		if !errors.As(err, &de) {
			t.Errorf("%q: expected *BodyDecodeError, got %v", body, err)
			continue
		}
		if de.Unwrap() == nil || !strings.Contains(err.Error(), "not valid JSON") {
			t.Errorf("%q: %v", body, err)
		}
		// 出错后请求体仍然完整
		rest, _ := io.ReadAll(r.Body)
		if string(rest) != body {
			t.Errorf("%q: body left as %q", body, rest)
		}
	}
}

func TestInputFromHTTPBodyLimit(t *testing.T) {
	big := `{"s": "` + strings.Repeat("x", int(DefaultMaxBodyBytes)) + `"}`

	// 默认 1 MB
	r := newReq("POST", "/", "application/json", big)
	_, err := InputFromHTTP(r)
	var te *BodyTooLargeError
	if !errors.As(err, &te) || te.Limit != DefaultMaxBodyBytes {
		t.Fatalf("expected *BodyTooLargeError with the default limit, got %v", err)
	}
	if rest, _ := io.ReadAll(r.Body); string(rest) != big {
		t.Errorf("body must stay complete after a too-large error (got %d bytes)", len(rest))
	}

	// 调大上限
	if _, err := InputFromHTTP(newReq("POST", "/", "application/json", big), WithMaxBodyBytes(4<<20)); err != nil {
		t.Errorf("raised limit: %v", err)
	}
	// 0 表示不限制
	if _, err := InputFromHTTP(newReq("POST", "/", "application/json", big), WithMaxBodyBytes(0)); err != nil {
		t.Errorf("unlimited: %v", err)
	}
	// 恰好等于上限可以通过，多一个字节不行
	exact := `{"s":"12"}` // 10 字节
	if _, err := InputFromHTTP(newReq("POST", "/", "application/json", exact), WithMaxBodyBytes(10)); err != nil {
		t.Errorf("exactly at the limit: %v", err)
	}
	_, err = InputFromHTTP(newReq("POST", "/", "application/json", exact), WithMaxBodyBytes(9))
	if !errors.As(err, &te) || te.Limit != 9 {
		t.Errorf("one byte over: %v", err)
	}
}

func TestInputFromHTTPNil(t *testing.T) {
	if _, err := InputFromHTTP(nil); err == nil {
		t.Error("nil request must be an error")
	}
	// 手工构造、没有 URL 和 Body 的请求也不应 panic
	in, err := InputFromHTTP(&http.Request{Header: http.Header{}})
	if err != nil || in.Body != nil {
		t.Errorf("bare request: %#v, %v", in, err)
	}
}

func TestHeaderValues(t *testing.T) {
	got := HeaderValues(http.Header{
		"X-Lang":       {"zh"},
		"Content-Type": {"application/json"},
		"X_Trace.Id":   {"t1"},
		"Accept":       {"a", "b"},
		"Empty":        {},
	})
	want := map[string]any{
		"x-lang":       "zh",
		"content-type": "application/json",
		"x_trace.id":   "t1",
		"accept":       "a",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
	// 只差大小写的两个 key：按排序先出现的为准，结果稳定
	dup := HeaderValues(map[string][]string{"x-lang": {"lower"}, "X-Lang": {"canonical"}})
	if !reflect.DeepEqual(dup, map[string]any{"x-lang": "canonical"}) {
		t.Errorf("got %#v", dup)
	}
	if len(HeaderValues(nil)) != 0 {
		t.Error("nil input must give an empty map")
	}
}

func TestValidateHeaderWithDash(t *testing.T) {
	// 带 - 的请求头在 validate 里同样用方括号，field 原样返回这个路径
	tp := New(MySQL).MustParse(`{{validate $.request.header['x-token'] rule="required" message="缺少 x-token"}}select 1`)
	r := newReq("GET", "/", "", "")
	in, _ := InputFromHTTP(r)
	ve, err := tp.Validate(in.Data())
	if err != nil {
		t.Fatal(err)
	}
	want := ValidationErrors{{Field: "$.request.header['x-token']", Rule: "required", Message: "缺少 x-token"}}
	if !reflect.DeepEqual(ve, want) {
		t.Errorf("got %#v", ve)
	}
}
