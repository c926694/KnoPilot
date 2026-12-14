package tools

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"
)

// ValidationError 描述一项工具参数错误。
type ValidationError struct {
	Param   string
	Message string
}

// ValidateParams 校验 required、type、enum、数值边界和 Unicode 字符长度。
func ValidateParams(args json.RawMessage, schema json.RawMessage) []ValidationError {
	if len(args) == 0 || len(schema) == 0 {
		return nil
	}
	var definition map[string]any
	if json.Unmarshal(schema, &definition) != nil {
		return nil
	}
	properties, _ := definition["properties"].(map[string]any)
	if len(properties) == 0 {
		return nil
	}
	var fields map[string]any
	if json.Unmarshal(args, &fields) != nil {
		return []ValidationError{{Message: "参数必须是 JSON 对象"}}
	}
	var errors []ValidationError
	if required, ok := definition["required"].([]any); ok {
		for _, item := range required {
			name, ok := item.(string)
			if !ok {
				continue
			}
			value, present := fields[name]
			if !present || value == nil {
				errors = append(errors, ValidationError{Param: name, Message: fmt.Sprintf("required parameter '%s' is missing", name)})
			}
		}
	}
	for name, value := range fields {
		property, ok := properties[name].(map[string]any)
		if !ok {
			continue
		}
		errors = append(errors, validateProperty(name, value, property)...)
	}
	return errors
}

func validateProperty(name string, value any, property map[string]any) []ValidationError {
	if value == nil {
		return nil
	}
	target, _ := property["type"].(string)
	if target != "" && !checkType(value, target) {
		return []ValidationError{{Param: name, Message: fmt.Sprintf("parameter '%s' should be type '%s'", name, target)}}
	}
	var errors []ValidationError
	if values, ok := property["enum"].([]any); ok && len(values) > 0 && !isInEnum(value, values) {
		errors = append(errors, ValidationError{Param: name, Message: fmt.Sprintf("parameter '%s' must be one of [%s]", name, formatEnum(values))})
	}
	if target == "number" || target == "integer" {
		number := numberValue(value)
		if minimum, ok := property["minimum"].(float64); ok && number < minimum {
			errors = append(errors, ValidationError{Param: name, Message: fmt.Sprintf("parameter '%s' must be >= %v", name, minimum)})
		}
		if maximum, ok := property["maximum"].(float64); ok && number > maximum {
			errors = append(errors, ValidationError{Param: name, Message: fmt.Sprintf("parameter '%s' must be <= %v", name, maximum)})
		}
	}
	if target == "string" {
		if text, ok := value.(string); ok {
			length := float64(utf8.RuneCountInString(text))
			if minimum, ok := property["minLength"].(float64); ok && length < minimum {
				errors = append(errors, ValidationError{Param: name, Message: fmt.Sprintf("parameter '%s' must have at least %d characters", name, int(minimum))})
			}
			if maximum, ok := property["maxLength"].(float64); ok && length > maximum {
				errors = append(errors, ValidationError{Param: name, Message: fmt.Sprintf("parameter '%s' must have at most %d characters", name, int(maximum))})
			}
		}
	}
	return errors
}

func checkType(value any, target string) bool {
	switch target {
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		_, ok := value.(float64)
		return ok
	case "integer":
		number, ok := value.(float64)
		return ok && number == float64(int64(number))
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "object":
		_, ok := value.(map[string]any)
		return ok
	default:
		return true
	}
}

func isInEnum(value any, values []any) bool {
	for _, item := range values {
		if reflect.DeepEqual(value, item) {
			return true
		}
	}
	return false
}

func formatEnum(values []any) string {
	formatted := make([]string, len(values))
	for i, value := range values {
		formatted[i] = fmt.Sprintf("%v", value)
	}
	return strings.Join(formatted, ", ")
}

func numberValue(value any) float64 {
	number, _ := value.(float64)
	return number
}

// FormatValidationErrors 将参数错误转换为模型可读的单条消息。
func FormatValidationErrors(errors []ValidationError) string {
	if len(errors) == 0 {
		return ""
	}
	messages := make([]string, len(errors))
	for i, item := range errors {
		messages[i] = item.Message
	}
	return "Parameter validation failed: " + strings.Join(messages, "; ")
}
