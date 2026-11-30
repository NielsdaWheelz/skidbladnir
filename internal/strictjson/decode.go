// Package strictjson decodes bounded protocol documents without accepting
// ambiguous object members, invalid UTF-8, unknown fields, or trailing values.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const maximumNestingDepth = 64

// Decode checks syntax and the destination schema before assigning the document.
// An ordinary concrete struct requires an object. A pointer destination can hold null.
func Decode(encoded []byte, target any) error {
	if !utf8.Valid(encoded) {
		return errors.New("JSON is not UTF-8")
	}
	if !validUnicodeScalarEscapes(encoded) {
		return errors.New("JSON contains an invalid Unicode escape")
	}
	destination := reflect.TypeOf(target)
	if destination == nil || destination.Kind() != reflect.Pointer {
		return errors.New("JSON target must be a pointer")
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	if err := make(structSchemas).checkValue(decoder, destination.Elem(), false, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("JSON has trailing data")
	}
	decoder = json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errSchema
	}
	return nil
}

var errSchema = errors.New("JSON document does not match its schema")
var jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()

type structSchemas map[reflect.Type]map[string]reflect.StructField

// A nil schema checks syntax alone, including duplicate names inside a custom
// unmarshaler or raw message. encoding/json owns scalar conversion.
func (schemas structSchemas) checkValue(decoder *json.Decoder, schema reflect.Type, required bool, depth int) error {
	token, err := decoder.Token()
	if err != nil || depth > maximumNestingDepth {
		return errSchema
	}
	if token == nil {
		if schema != nil && (required || depth == 0 && schema.Kind() == reflect.Struct) && !reflect.PointerTo(schema).Implements(jsonUnmarshalerType) {
			switch schema.Kind() {
			case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface:
			default:
				return errSchema
			}
		}
		return nil
	}
	for schema != nil && schema.Kind() == reflect.Pointer {
		schema = schema.Elem()
	}
	if schema != nil && reflect.PointerTo(schema).Implements(jsonUnmarshalerType) {
		schema = nil
	}
	var element reflect.Type
	var fields map[string]reflect.StructField
	if schema != nil {
		switch schema.Kind() {
		case reflect.Struct:
			if token != json.Delim('{') {
				return errSchema
			}
			fields, err = schemas.structFields(schema)
			if err != nil {
				return err
			}
		case reflect.Map:
			if schema.Key().Kind() == reflect.String {
				if token != json.Delim('{') {
					return errSchema
				}
				element = schema.Elem()
			}
		case reflect.Array, reflect.Slice:
			if token != json.Delim('[') {
				return errSchema
			}
			element = schema.Elem()
		}
	}
	switch token {
	case json.Delim('{'):
		return schemas.checkObject(decoder, fields, element, depth)
	case json.Delim('['):
		for decoder.More() {
			if err := schemas.checkValue(decoder, element, false, depth+1); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	}
	return nil
}

func (schemas structSchemas) checkObject(decoder *json.Decoder, fields map[string]reflect.StructField, element reflect.Type, depth int) error {
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok || seen[name] {
			return errSchema
		}
		seen[name] = true
		member, required := element, false
		if fields != nil {
			field, found := fields[name]
			if !found {
				return errSchema
			}
			member, required = field.Type, field.Tag.Get("required") == "true"
		}
		if err := schemas.checkValue(decoder, member, required, depth+1); err != nil {
			return err
		}
	}
	for name, field := range fields {
		if field.Tag.Get("required") == "true" && !seen[name] {
			return errSchema
		}
	}
	_, err := decoder.Token()
	return err
}

func (schemas structSchemas) structFields(targetType reflect.Type) (map[string]reflect.StructField, error) {
	if fields := schemas[targetType]; fields != nil {
		return fields, nil
	}
	fields := make(map[string]reflect.StructField)
	for index := 0; index < targetType.NumField(); index++ {
		field := targetType.Field(index)
		if !field.IsExported() {
			continue
		}
		tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if tag == "-" {
			continue
		}
		if field.Anonymous && tag == "" {
			return nil, errors.New("embedded JSON schema fields are unsupported")
		}
		if tag == "" {
			tag = field.Name
		}
		if _, duplicate := fields[tag]; duplicate {
			return nil, errors.New("JSON schema member is duplicated")
		}
		fields[tag] = field
	}
	schemas[targetType] = fields
	return fields, nil
}

func validUnicodeScalarEscapes(encoded []byte) bool {
	quoted := false
	for i := 0; i < len(encoded); i++ {
		switch encoded[i] {
		case '"':
			quoted = !quoted
		case '\\':
			if !quoted {
				continue
			}
			i++
			if i == len(encoded) {
				return false
			}
			if encoded[i] != 'u' {
				continue
			}
			first, ok := escapedCodeUnit(encoded[i:])
			if !ok {
				return false
			}
			i += 4
			if utf16.IsSurrogate(first) {
				if i+1 == len(encoded) || encoded[i+1] != '\\' {
					return false
				}
				second, ok := escapedCodeUnit(encoded[i+2:])
				if !ok || utf16.DecodeRune(first, second) == utf8.RuneError {
					return false
				}
				i += 6
			}
		}
	}
	return !quoted
}

func escapedCodeUnit(encoded []byte) (rune, bool) {
	if len(encoded) < 5 || encoded[0] != 'u' {
		return 0, false
	}
	value, err := strconv.ParseUint(string(encoded[1:5]), 16, 16)
	return rune(value), err == nil
}
