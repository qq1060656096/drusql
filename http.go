package drusql

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sort"
	"strings"
)

// DefaultMaxBodyBytes 是 InputFromHTTP 读取请求体的默认上限：1 MB。
const DefaultMaxBodyBytes int64 = 1 << 20

// BodyTooLargeError 表示请求体超过了大小上限，通常对应 HTTP 413。
type BodyTooLargeError struct {
	Limit int64 // 上限，单位字节
}

func (e *BodyTooLargeError) Error() string {
	return fmt.Sprintf("drusql: request body is larger than %d bytes", e.Limit)
}

// BodyDecodeError 表示请求体不是合法的 JSON，通常对应 HTTP 400。
type BodyDecodeError struct {
	Err error
}

func (e *BodyDecodeError) Error() string {
	return "drusql: request body is not valid JSON: " + e.Err.Error()
}

func (e *BodyDecodeError) Unwrap() error { return e.Err }

type httpOptions struct {
	maxBody int64
}

// HTTPOption 调整 InputFromHTTP 的行为。
type HTTPOption func(*httpOptions)

// WithMaxBodyBytes 设置请求体的大小上限；n <= 0 表示不限制。
func WithMaxBodyBytes(n int64) HTTPOption {
	return func(o *httpOptions) { o.maxBody = n }
}

// InputFromHTTP 用一个 HTTP 请求填好 Input 里的 Body、Query 和 Header：
//
//	Body    JSON 解码后的请求体（$.request.body）
//	Query   URL 查询参数，规则同 QueryValues（$.request.query）
//	Header  请求头，key 转成小写，规则同 HeaderValues（$.request.header）
//
// PathParams、Session、System 和 Vars 不在 *http.Request 里，由调用方接着填：
//
//	in, err := drusql.InputFromHTTP(r)
//	if err != nil { ... }
//	in.PathParams = ...
//	in.Session = ...
//	res, err := tpl.Exec(in.Data())
//
// 关于请求体：
//   - 只解析 JSON。Content-Type 为空、application/json 或 xxx+json 时读取并解码；
//     其他类型（表单、文件上传等）不读取，Body 保持为空。
//   - 请求体为空时 Body 为空，不报错。
//   - 默认最多读取 1 MB，超过返回 *BodyTooLargeError；用 WithMaxBodyBytes 调整。
//   - 不是合法 JSON 时返回 *BodyDecodeError。
//   - 读完后会把内容放回 r.Body，之后的处理函数还可以再读一次。
func InputFromHTTP(r *http.Request, opts ...HTTPOption) (Input, error) {
	if r == nil {
		return Input{}, errors.New("drusql: nil *http.Request")
	}
	o := httpOptions{maxBody: DefaultMaxBodyBytes}
	for _, opt := range opts {
		opt(&o)
	}

	in := Input{Header: HeaderValues(r.Header)}
	if r.URL != nil {
		in.Query = QueryValues(r.URL.Query())
	} else {
		in.Query = map[string]any{}
	}

	body, err := readJSONBody(r, o.maxBody)
	if err != nil {
		return Input{}, err
	}
	in.Body = body
	return in, nil
}

// replayBody 让已经读出的内容可以被再读一次，同时保留原始 Body 的 Close。
type replayBody struct {
	io.Reader
	io.Closer
}

func isJSONContentType(ct string) bool {
	if strings.TrimSpace(ct) == "" {
		return true
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return mt == "application/json" || strings.HasSuffix(mt, "+json")
}

func readJSONBody(r *http.Request, limit int64) (any, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		return nil, nil
	}
	orig := r.Body
	var src io.Reader = orig
	if limit > 0 {
		src = io.LimitReader(orig, limit+1)
	}
	buf, err := io.ReadAll(src)
	// 无论成败都把读出的内容放回去
	r.Body = &replayBody{Reader: io.MultiReader(bytes.NewReader(buf), orig), Closer: orig}
	if err != nil {
		return nil, fmt.Errorf("drusql: reading request body: %w", err)
	}
	if limit > 0 && int64(len(buf)) > limit {
		return nil, &BodyTooLargeError{Limit: limit}
	}
	if len(bytes.TrimSpace(buf)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(buf))
	dec.UseNumber() // 保留大整数的精度
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, &BodyDecodeError{Err: err}
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, &BodyDecodeError{Err: errors.New("unexpected data after the JSON value")}
	}
	return v, nil
}

// HeaderValues 把请求头（http.Header，即 map[string][]string）转成模板适用的形式：
// key 只转成小写，其他字符保持原样；同名多值的头只取第一个值。
//
//	X-Lang: zh          -> {"x-lang": "zh"}
//	Content-Type: ...   -> {"content-type": "..."}
//
// 名字里带 - 的头在模板里要用方括号：$.request.header['x-lang']；
// 不带 - 的可以用点号：$.request.header.authorization。
func HeaderValues(header map[string][]string) map[string]any {
	keys := make([]string, 0, len(header))
	for k := range header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]any, len(header))
	for _, k := range keys {
		vals := header[k]
		if len(vals) == 0 {
			continue
		}
		lk := strings.ToLower(k)
		if _, dup := out[lk]; !dup {
			out[lk] = vals[0]
		}
	}
	return out
}
