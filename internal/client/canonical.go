package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	remotev1 "github.com/FireflyTang/codex-remote-client/protocol/gen/go/codex/remote/v1"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// validateCanonicalFrameJSON rejects the deliberately permissive ProtoJSON
// input alternatives that are not emitted by protojson.Marshal. In particular,
// 64-bit integers must be quoted decimal strings and enums must be symbolic
// strings at every nesting depth. Descriptors keep this independent of field
// names and future protocol message additions.
func validateCanonicalFrameJSON(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return errorsCanonical("multiple JSON values")
		}
		return err
	}
	descriptor := (&remotev1.Frame{}).ProtoReflect().Descriptor()
	return validateCanonicalMessage(value, descriptor, "Frame")
}

func validateCanonicalMessage(value any, descriptor protoreflect.MessageDescriptor, path string) error {
	object, ok := value.(map[string]any)
	if !ok {
		return errorsCanonical(path + " must be an object")
	}
	fields := descriptor.Fields()
	for name, child := range object {
		field := fields.ByJSONName(name)
		if field == nil || field.JSONName() != name {
			return errorsCanonical(fmt.Sprintf("%s.%s is not a canonical field name", path, name))
		}
		fieldPath := path + "." + name
		if child == nil {
			return errorsCanonical(fieldPath + " must be omitted instead of null")
		}
		if field.IsMap() {
			entries, ok := child.(map[string]any)
			if !ok {
				return errorsCanonical(fieldPath + " must be an object")
			}
			for key, entry := range entries {
				if err := validateCanonicalValue(entry, field.MapValue(), fieldPath+"["+strconv.Quote(key)+"]"); err != nil {
					return err
				}
			}
			continue
		}
		if field.IsList() {
			items, ok := child.([]any)
			if !ok {
				return errorsCanonical(fieldPath + " must be an array")
			}
			for i, item := range items {
				if item == nil {
					return errorsCanonical(fmt.Sprintf("%s[%d] must not be null", fieldPath, i))
				}
				if err := validateCanonicalValue(item, field, fmt.Sprintf("%s[%d]", fieldPath, i)); err != nil {
					return err
				}
			}
			continue
		}
		if err := validateCanonicalValue(child, field, fieldPath); err != nil {
			return err
		}
	}
	return nil
}

func validateCanonicalValue(value any, descriptor protoreflect.FieldDescriptor, path string) error {
	switch descriptor.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return validateCanonicalMessage(value, descriptor.Message(), path)
	case protoreflect.EnumKind:
		if _, ok := value.(string); !ok {
			return errorsCanonical(path + " enum must be a symbolic string")
		}
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		text, ok := value.(string)
		if !ok {
			return errorsCanonical(path + " 64-bit integer must be a quoted decimal string")
		}
		parsed, err := strconv.ParseInt(text, 10, 64)
		if err != nil || strconv.FormatInt(parsed, 10) != text {
			return errorsCanonical(path + " is not a canonical signed decimal string")
		}
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		text, ok := value.(string)
		if !ok {
			return errorsCanonical(path + " 64-bit integer must be a quoted decimal string")
		}
		parsed, err := strconv.ParseUint(text, 10, 64)
		if err != nil || strconv.FormatUint(parsed, 10) != text {
			return errorsCanonical(path + " is not a canonical unsigned decimal string")
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		if err := validateJSONInteger(value, 32, true); err != nil {
			return errorsCanonical(path + ": " + err.Error())
		}
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		if err := validateJSONInteger(value, 32, false); err != nil {
			return errorsCanonical(path + ": " + err.Error())
		}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		switch number := value.(type) {
		case json.Number:
			if _, err := strconv.ParseFloat(number.String(), 64); err != nil {
				return errorsCanonical(path + " must be a JSON number")
			}
		case string:
			if number != "NaN" && number != "Infinity" && number != "-Infinity" {
				return errorsCanonical(path + " has an invalid special float")
			}
		default:
			return errorsCanonical(path + " must be a JSON number")
		}
	case protoreflect.BoolKind:
		if _, ok := value.(bool); !ok {
			return errorsCanonical(path + " must be a boolean")
		}
	case protoreflect.StringKind, protoreflect.BytesKind:
		if _, ok := value.(string); !ok {
			return errorsCanonical(path + " must be a string")
		}
	default:
		return errorsCanonical(fmt.Sprintf("%s uses unsupported protobuf kind %s", path, descriptor.Kind()))
	}
	return nil
}

func validateJSONInteger(value any, bits int, signed bool) error {
	number, ok := value.(json.Number)
	if !ok {
		return errorsCanonical("integer must be a JSON number")
	}
	text := number.String()
	if strings.ContainsAny(text, ".eE+") {
		return errorsCanonical("integer must use canonical decimal notation")
	}
	if signed {
		parsed, err := strconv.ParseInt(text, 10, bits)
		if err != nil || strconv.FormatInt(parsed, 10) != text {
			return errorsCanonical("invalid signed integer")
		}
		return nil
	}
	parsed, err := strconv.ParseUint(text, 10, bits)
	if err != nil || strconv.FormatUint(parsed, 10) != text {
		return errorsCanonical("invalid unsigned integer")
	}
	return nil
}

func errorsCanonical(message string) error {
	return fmt.Errorf("non-canonical ProtoJSON: %s", message)
}
