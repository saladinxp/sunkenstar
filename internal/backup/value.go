package backup

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"entgo.io/ent/schema/field"

	"sunkenstar/internal/db"
	"sunkenstar/internal/say"
)

// 备份包里每个值的写法都是固定的，同一份数据不管来自 PostgreSQL 还是 SQLite，写出来的字节都一样，
// 所以导入以后从新数据库读回来再写一遍，就能用校验值核对有没有丢东西、有没有变样。
//
//	整数        JSON 数字
//	小数        JSON 数字（最短的能原样读回的写法）
//	布尔        true / false（SQLite 里存的是 0 / 1）
//	字符串      JSON 字符串，不转义 < > &，备份包里的 HTML 还能直接看；空字符和坏掉的 UTF-8 写成"�"（见 db.CleanText）
//	时间        UTC，精确到微秒，固定 6 位小数：2026-12-19T03:15:00.123456Z（PostgreSQL 只存到微秒）
//	二进制      base64
//	JSON        按键排序、去掉空白后原样嵌进去
const timeLayout = "2006-01-02T15:04:05.000000Z"

// encodeValue 把从数据库读出的值按上面的写法追加到 buf。
func encodeValue(buf []byte, typ field.Type, v any) ([]byte, error) {
	if v == nil {
		return append(buf, "null"...), nil
	}
	switch typ {
	case field.TypeBool:
		b, err := toBool(v)
		if err != nil {
			return nil, err
		}
		return strconv.AppendBool(buf, b), nil
	case field.TypeInt, field.TypeInt8, field.TypeInt16, field.TypeInt32, field.TypeInt64,
		field.TypeUint, field.TypeUint8, field.TypeUint16, field.TypeUint32, field.TypeUint64:
		n, err := toInt(v)
		if err != nil {
			return nil, err
		}
		return strconv.AppendInt(buf, n, 10), nil
	case field.TypeFloat32, field.TypeFloat64:
		f, err := toFloat(v)
		if err != nil {
			return nil, err
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, say.Errorf("小数 %v 没法写进 JSON", f)
		}
		return strconv.AppendFloat(buf, f, 'g', -1, 64), nil
	case field.TypeTime:
		t, err := toTime(v)
		if err != nil {
			return nil, err
		}
		buf = append(buf, '"')
		buf = t.UTC().Truncate(time.Microsecond).AppendFormat(buf, timeLayout)
		return append(buf, '"'), nil
	case field.TypeBytes:
		b, err := toBytes(v)
		if err != nil {
			return nil, err
		}
		buf = append(buf, '"')
		buf = base64.StdEncoding.AppendEncode(buf, b)
		return append(buf, '"'), nil
	case field.TypeJSON:
		b, err := toBytes(v)
		if err != nil {
			return nil, err
		}
		return appendCanonicalJSON(buf, b)
	default: // 字符串、枚举、UUID 等
		s, err := toString(v)
		if err != nil {
			return nil, err
		}
		return appendString(buf, db.CleanText(s)), nil
	}
}

// cleanLine 把一行里写着的空字符（\u0000）换成"�"，和 encodeValue 现在的写法一样。v0.12.1 和更早的版本从 SQLite
// 备份时照原样写着它，PostgreSQL 存不进去。没有就原样返回，不另外抄一份。
func cleanLine(line []byte) []byte {
	if !bytes.Contains(line, []byte(`\u0000`)) {
		return line
	}
	out := make([]byte, 0, len(line))
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] != '\\' || i+1 >= len(line):
			out = append(out, line[i])
		case bytes.HasPrefix(line[i:], []byte(`\u0000`)):
			out = append(out, "\uFFFD"...)
			i += 5
		default: // 别的转义两个字节一起抄：\\u0000 是一条反斜杠和五个普通的字
			out = append(out, line[i], line[i+1])
			i++
		}
	}
	return out
}

// decodeValue 把备份包里的值换成写数据库用的 Go 值。
func decodeValue(typ field.Type, raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, say.Errorf("缺少值")
	}
	if string(raw) == "null" {
		return nil, nil
	}
	switch typ {
	case field.TypeBool:
		var b bool
		err := json.Unmarshal(raw, &b)
		return b, err
	case field.TypeInt, field.TypeInt8, field.TypeInt16, field.TypeInt32, field.TypeInt64,
		field.TypeUint, field.TypeUint8, field.TypeUint16, field.TypeUint32, field.TypeUint64:
		var n int64
		err := json.Unmarshal(raw, &n)
		return n, err
	case field.TypeFloat32, field.TypeFloat64:
		var f float64
		err := json.Unmarshal(raw, &f)
		return f, err
	case field.TypeTime:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return nil, err
		}
		return t.UTC(), nil
	case field.TypeBytes:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		return base64.StdEncoding.DecodeString(s)
	case field.TypeJSON:
		if !json.Valid(raw) {
			return nil, say.Errorf("不是合法的 JSON")
		}
		return string(raw), nil
	default:
		var s string
		err := json.Unmarshal(raw, &s)
		return s, err
	}
}

// zeroValue 是备份里没有、数据库又不允许为空的列要填的值：
// 旧版本的备份导入新版本时，新加的列用它。
func zeroValue(typ field.Type, enums []string, def any) any {
	if def != nil {
		return def
	}
	switch typ {
	case field.TypeBool:
		return false
	case field.TypeInt, field.TypeInt8, field.TypeInt16, field.TypeInt32, field.TypeInt64,
		field.TypeUint, field.TypeUint8, field.TypeUint16, field.TypeUint32, field.TypeUint64:
		return int64(0)
	case field.TypeFloat32, field.TypeFloat64:
		return float64(0)
	case field.TypeTime:
		return time.Now().UTC()
	case field.TypeBytes:
		return []byte{}
	case field.TypeJSON:
		return "null"
	case field.TypeEnum:
		if len(enums) > 0 {
			return enums[0]
		}
	}
	return ""
}

func toBool(v any) (bool, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case int64:
		return x != 0, nil
	case []byte:
		return strconv.ParseBool(string(x))
	case string:
		return strconv.ParseBool(x)
	}
	return false, say.Errorf("没法把 %T 当成布尔值", v)
}

func toInt(v any) (int64, error) {
	switch x := v.(type) {
	case int64:
		return x, nil
	case int32:
		return int64(x), nil
	case int16:
		return int64(x), nil
	case int8:
		return int64(x), nil
	case int:
		return int64(x), nil
	case uint32:
		return int64(x), nil
	case uint64:
		if x > math.MaxInt64 {
			return 0, say.Errorf("整数 %d 太大", x)
		}
		return int64(x), nil
	case float64:
		if x != math.Trunc(x) {
			return 0, say.Errorf("%v 不是整数", x)
		}
		return int64(x), nil
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	case []byte:
		return strconv.ParseInt(string(x), 10, 64)
	case string:
		return strconv.ParseInt(x, 10, 64)
	}
	return 0, say.Errorf("没法把 %T 当成整数", v)
}

func toFloat(v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case int32:
		return float64(x), nil
	case int:
		return float64(x), nil
	case []byte:
		return strconv.ParseFloat(string(x), 64)
	case string:
		return strconv.ParseFloat(x, 64)
	}
	return 0, say.Errorf("没法把 %T 当成小数", v)
}

// SQLite 把时间存成文本，驱动一般会解析成 time.Time，解析不了时按这些格式自己来。
var timeLayouts = []string{
	"2006-01-02 15:04:05.999999999-07:00",
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999 -0700 MST", // time.Time.String()
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02",
}

func toTime(v any) (time.Time, error) {
	var s string
	switch x := v.(type) {
	case time.Time:
		return x, nil
	case string:
		s = x
	case []byte:
		s = string(x)
	case int64: // unix 秒
		return time.Unix(x, 0), nil
	default:
		return time.Time{}, say.Errorf("没法把 %T 当成时间", v)
	}
	s = strings.TrimSpace(s)
	// Go 的 time.String() 会带上单调时钟读数（" m=+0.0001"），去掉它。
	if i := strings.Index(s, " m="); i > 0 {
		s = s[:i]
	}
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, say.Errorf("没法把 %q 当成时间", s)
}

func toBytes(v any) ([]byte, error) {
	switch x := v.(type) {
	case []byte:
		return x, nil
	case string:
		return []byte(x), nil
	}
	return nil, say.Errorf("没法把 %T 当成二进制", v)
}

func toString(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case []byte:
		return string(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64), nil
	case bool:
		return strconv.FormatBool(x), nil
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano), nil
	case fmt.Stringer:
		return x.String(), nil
	}
	return "", say.Errorf("没法把 %T 当成字符串", v)
}

// appendString 把 s 写成 JSON 字符串。和 encoding/json 一样处理控制字符和无效的 UTF-8，但不转义 < > &。
func appendString(buf []byte, s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // 字符串一定能编码
	return append(buf, bytes.TrimSuffix(b.Bytes(), []byte{'\n'})...)
}

// appendCanonicalJSON 把一段 JSON 改写成固定写法：对象的键排序，去掉空白，数字原样保留。
// PostgreSQL 的 jsonb 会重排键、去掉空白，SQLite 存的是原文，统一以后两边才能对上。
func appendCanonicalJSON(buf, raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, say.Errorf("不是合法的 JSON：%w", err)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return append(buf, bytes.TrimSuffix(b.Bytes(), []byte{'\n'})...), nil
}
