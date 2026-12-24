package domain

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const MaxCatalogBytes = 4 << 20

var (
	ErrCatalogMissing     = errors.New("no stable Catalog release is published on GitHub yet")
	ErrCatalogDiscovery   = errors.New("could not check GitHub for a Catalog release")
	ErrCatalogDownload    = errors.New("could not download the Catalog from GitHub")
	ErrCatalogUnverified  = errors.New("could not verify the GitHub Catalog release")
	ErrCatalogInvalid     = errors.New("the Catalog release contains invalid content")
	ErrCatalogUnsupported = errors.New("the Catalog release uses an unsupported format")
)

// CatalogSnapshot is the exact accepted release asset and its identity.
type CatalogSnapshot struct {
	Repository string
	Tag        string
	SHA256     string
	Bytes      []byte
}

// Snapshot of schema/template-v1.schema.json from pantalan-templates at
// 349cafbf8d3562597bebc9079fde491871f86f0e. Validation never loads schemas online.
//
//go:embed template-v1.schema.json
var templateV1 []byte

const catalogV1 = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object", "additionalProperties": false,
  "required": ["schemaVersion", "templates"],
  "properties": {
    "schemaVersion": {"const": 1},
    "templates": {"type": "array", "maxItems": 512, "items": {
      "type": "object", "additionalProperties": false,
      "required": ["definition", "iconSvg", "guideMarkdown"],
      "properties": {
        "definition": {"$ref": "template-v1.schema.json"},
        "iconSvg": {"type": "string", "maxLength": 65536},
        "guideMarkdown": {"type": "string", "pattern": "\\S", "maxLength": 262144}
      }
    }}
  }
}`

type ecmaRegexp struct{ *regexp2.Regexp }

func (r ecmaRegexp) MatchString(s string) bool {
	match, err := r.Regexp.MatchString(s)
	return err == nil && match
}

var catalogSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	c.UseRegexpEngine(func(pattern string) (jsonschema.Regexp, error) {
		r, err := regexp2.Compile(pattern, regexp2.ECMAScript)
		if err != nil {
			return nil, err
		}
		r.MatchTimeout = 100 * time.Millisecond
		return ecmaRegexp{r}, nil
	})
	for name, data := range map[string][]byte{"template-v1.schema.json": templateV1, "catalog-v1.schema.json": []byte(catalogV1)} {
		schema, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		if err := c.AddResource(name, schema); err != nil {
			return nil, err
		}
	}
	return c.Compile("catalog-v1.schema.json")
})

// ValidateCatalog checks the versioned schema, declarations and embedded payloads before acceptance.
func ValidateCatalog(data []byte) error {
	if len(data) > MaxCatalogBytes || !utf8.Valid(data) {
		return ErrCatalogInvalid
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return ErrCatalogInvalid
	}
	if root, ok := value.(map[string]any); ok {
		if version, ok := root["schemaVersion"].(json.Number); ok {
			if major, err := version.Float64(); err == nil && major != 1 {
				return ErrCatalogUnsupported
			}
		}
	}
	schema, err := catalogSchema()
	if err != nil {
		return fmt.Errorf("compile Catalog schema: %w", err)
	}
	if err := schema.Validate(value); err != nil {
		return ErrCatalogInvalid
	}
	slugs := make(map[string]bool)
	for _, item := range value.(map[string]any)["templates"].([]any) {
		entry := item.(map[string]any)
		definition := catalogFields(entry["definition"].(map[string]any))
		slug := definition.text("slug")
		if slugs[slug] || !validCatalogDefinition(definition) || !staticCatalogIcon(entry["iconSvg"].(string)) {
			return ErrCatalogInvalid
		}
		slugs[slug] = true
	}
	return nil
}

// CatalogTemplates projects accepted bytes into the read-only Dashboard view.
func CatalogTemplates(data []byte) ([]CatalogTemplate, error) {
	var snapshot struct {
		Templates []struct {
			Definition struct {
				Slug, Name, Category, Description string
				Icon                              struct{ Attribution, License string }
			}
			IconSVG, GuideMarkdown string
		}
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("read accepted Catalog: %w", err)
	}
	out := make([]CatalogTemplate, len(snapshot.Templates))
	for i, entry := range snapshot.Templates {
		d := entry.Definition
		out[i] = CatalogTemplate{Slug: d.Slug, Name: d.Name, Category: d.Category, Description: d.Description,
			IconSVG: entry.IconSVG, IconAttribution: d.Icon.Attribution, IconLicense: d.Icon.License, GuideMarkdown: entry.GuideMarkdown}
	}
	return out, nil
}

const svgNamespace = "http://www.w3.org/2000/svg"

var (
	catalogSVGShapes     = strings.Fields("path rect circle ellipse line polyline polygon")
	catalogSVGElements   = strings.Fields("svg g title desc defs linearGradient radialGradient stop clipPath")
	catalogSVGAttributes = strings.Fields("id version viewBox width height x y x1 y1 x2 y2 cx cy r rx ry fx fy fr d points transform " +
		"preserveAspectRatio fill fill-rule fill-opacity stroke stroke-opacity stroke-width stroke-linecap stroke-linejoin " +
		"stroke-miterlimit stroke-dasharray stroke-dashoffset opacity clip-path clip-rule clipPathUnits gradientUnits gradientTransform spreadMethod offset stop-color stop-opacity")
	catalogSVGPaint = regexp.MustCompile(`(?i)^(?:[a-z]+|#[\da-f]{3,8}|(?:rgba?|hsla?)\([\d.,%+/\s-]+\)|url\(#[\w.-]+\))$`)
	catalogXMLDecl  = regexp.MustCompile(`^<\?xml[\t\r\n ]+version[\t\r\n ]*=[\t\r\n ]*(?:"1\.[01]"|'1\.[01]')` +
		`(?:[\t\r\n ]+encoding[\t\r\n ]*=[\t\r\n ]*(?:"(?i:utf-8)"|'(?i:utf-8)'))?` +
		`(?:[\t\r\n ]+standalone[\t\r\n ]*=[\t\r\n ]*(?:"(?:yes|no)"|'(?:yes|no)'))?[\t\r\n ]*\?>`)
)

func staticCatalogIcon(svg string) bool {
	svg = strings.TrimPrefix(svg, "\ufeff")
	// encoding/xml treats declarations as processing instructions without checking their position or grammar.
	svg = svg[len(catalogXMLDecl.FindString(svg)):]
	dec := xml.NewDecoder(strings.NewReader(svg))
	depth, nonRendering := 0, 0
	seenRoot, hasShape := false, false
	for {
		tok, err := dec.Token()
		if err != nil {
			return errors.Is(err, io.EOF) && depth == 0 && hasShape
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			shape := slices.Contains(catalogSVGShapes, name)
			if t.Name.Space != svgNamespace || (depth == 0 && (seenRoot || name != "svg")) || (!shape && !slices.Contains(catalogSVGElements, name)) || depth == 64 {
				return false
			}
			seenRoot = true
			depth++
			hasShape = hasShape || (shape && nonRendering == 0)
			if nonRendering > 0 || (name != "svg" && name != "g") {
				nonRendering++
			}
			for _, attr := range t.Attr {
				if attr.Name.Space == "" && attr.Name.Local == "xmlns" && attr.Value == svgNamespace {
					continue
				}
				if attr.Name.Space != "" || !slices.Contains(catalogSVGAttributes, attr.Name.Local) {
					return false
				}
				switch attr.Name.Local {
				case "fill", "stroke", "stop-color", "clip-path":
					if !catalogSVGPaint.MatchString(strings.TrimSpace(attr.Value)) {
						return false
					}
				}
			}
		case xml.EndElement:
			depth--
			if nonRendering > 0 {
				nonRendering--
			}
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		case xml.Directive, xml.ProcInst:
			return false
		}
	}
}
