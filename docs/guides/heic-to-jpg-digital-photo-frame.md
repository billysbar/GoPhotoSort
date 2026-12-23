# Convert a folder of HEIC photos to JPG for a digital photo frame

iPhones save photos as HEIC, and many digital photo frames only show JPG. The
frame then skips those photos or says the format isn't supported.

This guide converts a whole folder at once, on a Mac or Linux, with
[GoPhotoSort](https://github.com/billysbar/GoPhotoSort), a free command-line photo organizer. The JPGs go in a
new folder. They keep their full size, the date they were taken and their
location, and your original photos aren't changed.

**Only have a few photos?** On a Mac you don't need GoPhotoSort: select them in
Finder, right-click and choose *Quick Actions → Convert Image*.

## 1. Install GoPhotoSort

You need GoPhotoSort (its command is `gophoto`) and exiftool, a free tool that
copies the date and location into each JPG. Follow [step 1 of Getting Started](../GETTING-STARTED.md#step-1-install-it-one-time-only).

A Mac can already read HEIC. On Linux, you also need ImageMagick 7 with HEIC support.

## 2. Pick a folder of photos

Choose one trip or one year rather than everything. Other files in the folder,
such as videos, are copied too, and may not fit on the frame's card.

If your photos are in the Apple Photos app, export them to a folder first with
*File → Export*. If you choose JPEG there, they're already converted and you can
copy them straight to the frame.

## 3. See what would happen

Open Terminal and run this, with your own folder in place of
`~/Pictures/Holiday`. `Frame` is the new folder for the JPGs:

```
gophoto convert ~/Pictures/Holiday ~/Pictures/Frame --preview
```

Nothing is written yet. Look for the line that counts the photos:

```
📝 2 to convert, 1 to copy, 0 already present (skipped)
```

If a folder name has spaces, put quotes around it: `"/Volumes/My Drive/Holiday"`.

## 4. Convert the photos

Run it again without `--preview`:

```
gophoto convert ~/Pictures/Holiday ~/Pictures/Frame
```

HEIC photos become JPGs, and photos that are already JPGs are copied. Subfolders
stay the same:

| In `Holiday` (unchanged) | In `Frame` |
|--------------------------|------------|
| `day-1/IMG_1022.HEIC` | `day-1/IMG_1022.jpg` (converted) |
| `day-2/IMG_0412.jpg` | `day-2/IMG_0412.jpg` (copied) |

Each JPG also keeps its original's file date rather than getting today's, which
helps with frames that show photos in file-date order.

## 5. Copy them to the frame

Copy the contents of `Frame` to the frame's memory card or USB stick.

**Giving the frame to someone else?** The photos still contain the places where
they were taken. To remove those from the card, and only from the card, run this
with your card's name in place of `CARD` (on a Mac):

```
exiftool -r -P -overwrite_original -gps:all= '-xmp:gps*=' /Volumes/CARD
```

Don't run it on your original photos: it can't be undone.

## Adding and removing photos later

Run the same command after adding photos to `Holiday`, and only the new ones are
converted.

If you've deleted photos from `Holiday`, add `--prune` to remove their copies
from `Frame` as well. It lists them and asks first:

```
gophoto convert ~/Pictures/Holiday ~/Pictures/Frame --prune
```

`--prune` removes everything in `Frame` that isn't in `Holiday`, so don't keep
other photos there.

## If something goes wrong

- **The frame doesn't show some photos.** Check its manual for the largest photo
  it can show, and whether it looks inside subfolders. GoPhotoSort doesn't make
  photos smaller.
- **`no HEIC converter found`** (Linux): install ImageMagick 7 with HEIC support.
  Version 6 doesn't have the `magick` command that GoPhotoSort needs.
- **Anything else:** see [Troubleshooting](../REFERENCE.md#troubleshooting), or
  [every `convert` option](../REFERENCE.md#convert).
