package config

const DefaultTheme = "themes/2024"

type Theme struct {
	Name    string `json:"name"`
	Key     string `json:"key"`
	Author  string `json:"author"`
	Version string `json:"version"`
}

// Theme choices belong to the build, never to a client-provided filesystem path.
func Themes() []Theme {
	return []Theme{
		{"2023", "themes/2023", "Lan", "1.0"},
		{"2024", DefaultTheme, "Lan", "1.0"},
		{"浮光", "themes/glass", "Xiaosi", "2.0"},
	}
}

func ValidTheme(key string) bool {
	for _, theme := range Themes() {
		if key == theme.Key {
			return true
		}
	}
	return false
}
