// Package view 负责模板渲染。
//
// 模板全部编进二进制，部署时只有一个文件。
// 用标准的 html/template，不引入任何前端构建链。
package view

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"
)

//go:embed templates/*.html
var templateFS embed.FS

// baseName 是公共骨架，不作为独立页面渲染。
const baseName = "base.html"

// Renderer 持有解析好的模板集合。
type Renderer struct {
	pages map[string]*template.Template
	funcs template.FuncMap
}

// New 解析 templates 目录下的所有页面。
//
// 公共骨架放在 base.html，每个页面文件只定义 {{define "content"}} 块；
// 解析时把 base 和页面一起交给 template.Parse，两边共用同一个命名空间。
//
// timezone 返回当前的时区名（如 "Asia/Shanghai"）。
// 用函数而不是直接传值：管理员在设置里改了时区后，
// 已经解析好的模板不用重新构建。
func New(timezone func() string) (*Renderer, error) {
	funcs := template.FuncMap{
		// add 与 slice 是模板里常用的小工具
		"add": func(a, b int64) int64 { return a + b },
		"slice": func(s string, i int) string {
			if i >= len(s) {
				return s
			}

			return s[i:]
		},
		"upper": strings.ToUpper,
		// 把 UTC 时间戳转成配置的时区显示
		//
		// 不能用 t.Local()：那跟着服务器走。服务器装在日本（UTC）时，
		// 北京的管理员会看到差八小时的时间，排查时容易误判成数据是旧的。
		"localTime": func(v string) string {
			if v == "" {
				return v
			}

			t, err := time.Parse("2006-01-02 15:04:05", v)
			if err != nil {
				return v
			}

			return t.In(Timezone(timezone())).Format("2006-01-02 15:04")
		},
		// 字节数转人类可读
		"humanBytes": func(n int64) string {
			const unit = 1024

			if n < unit {
				return fmt.Sprintf("%d B", n)
			}

			div, exp := int64(unit), 0

			for v := n / unit; v >= unit; v /= unit {
				div *= unit
				exp++
			}

			return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
		},
		// 未读设置项显示占位符
		"or": func(v, fallback string) string {
			if strings.TrimSpace(v) == "" {
				return fallback
			}

			return v
		},
		// 判断字符串是否在列表里
		"has": func(list []string, v string) bool {
			for _, item := range list {
				if item == v {
					return true
				}
			}

			return false
		},
	}

	base, err := templateFS.ReadFile("templates/" + baseName)
	if err != nil {
		return nil, fmt.Errorf("读取骨架模板失败：%w", err)
	}

	entries, err := templateFS.ReadDir("templates")
	if err != nil {
		return nil, fmt.Errorf("读取模板目录失败：%w", err)
	}

	pages := map[string]*template.Template{}

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".html") || e.Name() == baseName {
			continue
		}

		raw, err := templateFS.ReadFile("templates/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("读取模板 %s 失败：%w", e.Name(), err)
		}

		// 骨架在前、页面在后，页面里可以覆盖 base 里的同名 block
		tpl, err := template.New(baseName).Funcs(funcs).Parse(string(base))
		if err != nil {
			return nil, fmt.Errorf("解析骨架模板失败：%w", err)
		}

		if _, err := tpl.Parse(string(raw)); err != nil {
			return nil, fmt.Errorf("解析模板 %s 失败：%w", e.Name(), err)
		}

		pages[strings.TrimSuffix(e.Name(), ".html")] = tpl
	}

	return &Renderer{pages: pages, funcs: funcs}, nil
}

// Has 判断某个页面模板是否存在，路由注册时用。
func (r *Renderer) Has(name string) bool {
	_, ok := r.pages[name]

	return ok
}

// Render 渲染页面并写入响应。
//
// 先渲染到内存再写出：模板中途报错时不会给客户端半截 HTML。
func (r *Renderer) Render(w http.ResponseWriter, status int, name string, data map[string]any) {
	tpl, ok := r.pages[name]

	if !ok {
		http.Error(w, "模板不存在："+name, http.StatusInternalServerError)

		return
	}

	if data == nil {
		data = map[string]any{}
	}

	var buf bytes.Buffer
	buf.Grow(4096)

	if err := tpl.Execute(&buf, data); err != nil {
		http.Error(w, "渲染失败："+err.Error(), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// RenderString 把模板渲染成字符串，用于局部片段。
func (r *Renderer) RenderString(name string, data map[string]any) (string, error) {
	tpl, ok := r.pages[name]

	if !ok {
		return "", fmt.Errorf("模板不存在：%s", name)
	}

	var buf bytes.Buffer

	if err := tpl.Execute(&buf, data); err != nil {
		return "", err
	}

	return buf.String(), nil
}
