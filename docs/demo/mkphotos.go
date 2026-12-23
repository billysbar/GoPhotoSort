//go:build ignore

// mkphotos writes a folder of small generated JPEGs for the README demo.
// It makes plain gradients (no real photos), then exiftool adds the GPS
// positions and capture dates that GoPhotoSort sorts by.
//
//	go run docs/demo/mkphotos.go <folder>
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
)

type photo struct {
	name     string
	lat, lon float64
	date     string // EXIF DateTimeOriginal; "" for none
	r, g, b  uint8
}

var photos = []photo{
	{"IMG_0412.jpg", 48.8584, 2.2945, "2023:05:14 09:12:00", 70, 120, 200},
	{"IMG_0413.jpg", 48.8606, 2.3376, "2023:05:14 15:40:00", 200, 150, 90},
	{"IMG_0587.jpg", 51.5007, -0.1246, "2023:09:02 11:05:00", 90, 160, 110},
	{"IMG_1022.jpg", 35.6586, 139.7454, "2024:04:03 18:30:00", 230, 120, 160},
	{"IMG_1031.jpg", 35.0116, 135.7681, "2024:04:06 08:20:00", 240, 190, 80},
	{"IMG_1077.jpg", 13.7500, 100.4913, "2024:04:12 13:15:00", 60, 180, 190},
	{"IMG_1078.jpg", 13.7500, 100.4913, "2024:04:12 13:16:00", 70, 190, 200},
	{"20240620_101500.jpg", 0, 0, "", 150, 150, 150}, // no GPS or EXIF: placed by the date in its name
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run docs/demo/mkphotos.go <folder>")
		os.Exit(2)
	}
	dir := os.Args[1]
	if err := os.MkdirAll(dir, 0755); err != nil {
		fail(err)
	}
	for _, p := range photos {
		path := filepath.Join(dir, p.name)
		if err := writeGradient(path, p.r, p.g, p.b); err != nil {
			fail(err)
		}
		args := []string{"-q", "-overwrite_original"}
		if p.date != "" {
			args = append(args, "-DateTimeOriginal="+p.date)
		}
		if p.lat != 0 || p.lon != 0 {
			args = append(args,
				fmt.Sprintf("-GPSLatitude=%f", abs(p.lat)), "-GPSLatitudeRef="+ref(p.lat, "N", "S"),
				fmt.Sprintf("-GPSLongitude=%f", abs(p.lon)), "-GPSLongitudeRef="+ref(p.lon, "E", "W"))
		}
		if len(args) > 2 {
			if out, err := exec.Command("exiftool", append(args, path)...).CombinedOutput(); err != nil {
				fail(fmt.Errorf("exiftool %s: %v: %s", p.name, err, out))
			}
		}
	}
}

func writeGradient(path string, r, g, b uint8) error {
	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	for y := 0; y < 240; y++ {
		k := float64(y) / 240
		for x := 0; x < 320; x++ {
			img.Set(x, y, color.RGBA{uint8(float64(r) * (1 - k/2)), uint8(float64(g) * (1 - k/2)), uint8(float64(b) * (1 - k/2)), 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 80}); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func ref(v float64, pos, neg string) string {
	if v < 0 {
		return neg
	}
	return pos
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
