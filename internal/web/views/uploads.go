package views

import (
	"context"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"sunkenstar/internal/i18n"
	"sunkenstar/internal/upload"
)

// FileExtText 是能传的附件，写在提示里："ZIP RAR 7Z……"。
func FileExtText() string { return strings.ToUpper(strings.Join(upload.FileExts, " ")) }

// fileTypes 是选文件的窗口里能选的扩展名：".zip,.rar……"。
func fileTypes() string { return "." + strings.Join(upload.FileExts, ",.") }

// uploadAttrs 是"图片""附件"按钮上给脚本看的东西：传到哪个输入框、多大、出错时说什么。
// 粘贴和拖进输入框的文件不分是点哪个按钮来的，所以两个按钮写的一样；files 表示这里能不能放附件（私信里不能）。
func uploadAttrs(ctx context.Context, p Page, target string, files bool) templ.Attributes {
	a := templ.Attributes{
		"data-upload":    target,
		"data-uploading": i18n.T(ctx, "upload.uploading"),
		"data-failed":    i18n.T(ctx, "upload.failed"),
		"data-wait":      i18n.T(ctx, "upload.wait"),
		"data-bad":       i18n.T(ctx, "upload.not_image"),
	}
	if p.UploadMax > 0 {
		a["data-max"] = strconv.FormatInt(p.UploadMax, 10)
		a["data-too-large"] = i18n.T(ctx, "upload.too_large", p.UploadMax>>20)
	}
	if files && p.FileMax > 0 {
		a["data-exts"] = strings.Join(upload.FileExts, " ")
		a["data-file-max"] = strconv.FormatInt(p.FileMax, 10)
		a["data-file-too-large"] = i18n.T(ctx, "file.too_large", p.FileMax>>20)
		if p.UploadMax > 0 {
			a["data-bad"] = i18n.T(ctx, "file.not_either", FileExtText())
		} else {
			a["data-bad"] = i18n.T(ctx, "file.not_file", FileExtText())
		}
	}
	return a
}
