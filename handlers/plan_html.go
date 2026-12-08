package handlers

// plan_html.go — limpia el HTML que sale del editor de texto del admin
// (descripción de los planes por giro) antes de guardarlo y mostrarlo en
// el index. Solo deja formato básico: negrita, cursiva, subrayado,
// párrafos, saltos, listas y enlaces http/https/mailto.

import (
	"html/template"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

var planAllowedTags = map[string]bool{
	"p": true, "br": true, "b": true, "strong": true, "i": true, "em": true,
	"u": true, "ul": true, "ol": true, "li": true, "a": true,
}

// sanitizePlanHTML deja solo las etiquetas permitidas, sin atributos
// (salvo href en enlaces). El texto de las etiquetas que se quitan se conserva.
func sanitizePlanHTML(in string) string {
	in = strings.TrimSpace(in)
	if in == "" {
		return ""
	}
	z := html.NewTokenizer(strings.NewReader(in))
	var b strings.Builder
	skip := 0 // dentro de <script>/<style>: se descarta todo
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			// io.EOF = terminó; otro error = HTML roto: se regresa lo que se llevaba
			return strings.TrimSpace(b.String())
		case html.TextToken:
			if skip == 0 {
				b.WriteString(html.EscapeString(string(z.Text())))
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			if tag == "script" || tag == "style" {
				if tt == html.StartTagToken {
					skip++
				}
				continue
			}
			if skip > 0 || !planAllowedTags[tag] {
				if tag == "div" && b.Len() > 0 {
					b.WriteString("<br>") // los <div> del editor son saltos de línea
				}
				continue
			}
			if tag == "br" {
				b.WriteString("<br>")
				continue
			}
			if tag == "a" {
				href := ""
				for hasAttr {
					var k, v []byte
					k, v, hasAttr = z.TagAttr()
					if string(k) == "href" {
						href = safePlanHref(string(v))
					}
				}
				if href == "" {
					b.WriteString("<a>")
				} else {
					b.WriteString(`<a href="` + html.EscapeString(href) + `" target="_blank" rel="noopener">`)
				}
				continue
			}
			b.WriteString("<" + tag + ">")
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == "script" || tag == "style" {
				if skip > 0 {
					skip--
				}
				continue
			}
			if skip == 0 && planAllowedTags[tag] && tag != "br" {
				b.WriteString("</" + tag + ">")
			}
		}
	}
}

func safePlanHref(v string) string {
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "mailto":
		return u.String()
	}
	return ""
}

// planDescriptionHTML regresa la descripción lista para el template.
// Si es texto plano (planes guardados antes del editor), se escapa.
func planDescriptionHTML(desc string) template.HTML {
	desc = strings.TrimSpace(desc)
	if desc == "" {
		return ""
	}
	if !strings.Contains(desc, "<") {
		return template.HTML(html.EscapeString(desc))
	}
	return template.HTML(sanitizePlanHTML(desc))
}
