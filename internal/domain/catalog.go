package domain

// CatalogTemplate is the read-only content shown to the Admin.
type CatalogTemplate struct {
	Slug            string `json:"slug"`
	Name            string `json:"name"`
	Category        string `json:"category"`
	Description     string `json:"description"`
	IconSVG         string `json:"icon_svg"`
	IconAttribution string `json:"icon_attribution"`
	IconLicense     string `json:"icon_license"`
	GuideMarkdown   string `json:"guide_markdown"`
}
