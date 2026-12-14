package tools

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// CastParams 按 JSON Schema 对模型传入的参数进行宽松类型转换。
func CastParams(args json.RawMessage, schema json.RawMessage) json.RawMessage {
	if len(args) == 0 || len(schema) == 0 {
		return args
	}
	var definition map[string]any
	if json.Unmarshal(schema, &definition) != nil {
		return args
	}
	properties, ok := definition["properties"].(map[string]any)
	if !ok || len(properties) == 0 {
		return args
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil {
		return args
	}
	changed := false
	for name, raw := range fields {
		property, ok := properties[name].(map[string]any)
		if !ok {
			continue
		}
		target, _ := property["type"].(string)
		if target == "" {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		if target == "string" || target == "integer" {
			decoder.UseNumber()
		}
		var value any
		if decoder.Decode(&value) != nil {
			continue
		}
		if number, ok := value.(json.Number); ok && target == "integer" && !strings.ContainsAny(string(raw), ".eE") {
			_ = number
			continue
		}
		converted, didCast := castValue(value, target)
		if !didCast {
			continue
		}
		encoded, err := json.Marshal(converted)
		if err != nil {
			return args
		}
		fields[name] = encoded
		changed = true
	}
	if !changed {
		return args
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return args
	}
	return encoded
}

func castValue(value any, target string) (any, bool) {
	switch target {
	case "array":
		if s, ok := value.(string); ok {
			var raw []json.RawMessage
			if json.Unmarshal([]byte(s), &raw) == nil {
				return raw, true
			}
			if strings.HasPrefix(strings.TrimSpace(s), "[") {
				return value, false
			}
			return []string{s}, true
		}
	case "boolean":
		if s, ok := value.(string); ok {
			switch strings.ToLower(s) {
			case "true", "1", "yes":
				return true, true
			case "false", "0", "no":
				return false, true
			}
		}
		if f, ok := value.(float64); ok {
			if f == 0 {
				return false, true
			}
			if f == 1 {
				return true, true
			}
		}
	case "integer":
		if number, ok := value.(json.Number); ok {
			return castIntegerNumber(number)
		}
		if s, ok := value.(string); ok {
			if integer, err := strconv.ParseInt(s, 10, 64); err == nil {
				return integer, true
			}
		}
		if f, ok := value.(float64); ok && f == float64(int64(f)) {
			return int64(f), true
		}
	case "number":
		if s, ok := value.(string); ok {
			if _, err := strconv.ParseFloat(s, 64); err == nil {
				var number json.Number
				if json.Unmarshal([]byte(s), &number) == nil {
					return number, true
				}
				return parseFiniteFloat(s)
			}
		}
	case "string":
		switch typed := value.(type) {
		case json.Number:
			return typed.String(), true
		case bool:
			return strconv.FormatBool(typed), true
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64), true
		case int64:
			return strconv.FormatInt(typed, 10), true
		}
	}
	return value, false
}

func parseFiniteFloat(input string) (any, bool) {
	value, err := strconv.ParseFloat(input, 64)
	if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
		return input, false
	}
	return value, true
}

func castIntegerNumber(number json.Number) (any, bool) {
	value, err := number.Float64()
	if err != nil || math.Trunc(value) != value {
		return number, false
	}
	if value == 0 {
		mantissa, _, _ := strings.Cut(strings.ToLower(number.String()), "e")
		if strings.ContainsAny(mantissa, "123456789") {
			return number, false
		}
		return int64(0), true
	}
	exact, ok := new(big.Rat).SetString(number.String())
	if !ok || !exact.IsInt() || !exact.Num().IsInt64() {
		return number, false
	}
	return exact.Num().Int64(), true
}
