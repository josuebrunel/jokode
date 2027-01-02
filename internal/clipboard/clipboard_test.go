package clipboard

import "testing"

func TestPickImageMimePrefersPNG(t *testing.T) {
	mime, ext, ok := pickImageMime(parseClipboardTypes("text/plain; charset=utf-8\nimage/jpeg\nimage/png\n"))
	if !ok || mime != "image/png" || ext != "png" {
		t.Fatalf("pickImageMime = %q %q %v, want image/png png true", mime, ext, ok)
	}
	mime, ext, ok = pickImageMime([]string{"TARGETS", "text/html", "image/jpeg"})
	if !ok || mime != "image/jpeg" || ext != "jpg" {
		t.Fatalf("jpeg fallback = %q %q %v", mime, ext, ok)
	}
	if _, _, ok := pickImageMime([]string{"text/plain", "UTF8_STRING"}); ok {
		t.Error("text clipboard should not be treated as an image")
	}
	mime, ext, ok = pickImageMime([]string{"image/x-custom"})
	if !ok || mime != "image/x-custom" || ext != "xcustom" {
		t.Fatalf("custom image = %q %q %v", mime, ext, ok)
	}
}
