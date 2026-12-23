# Sort photos into folders by location on a Mac or Linux

Phones save the place where each photo was taken inside the file, as GPS
coordinates. This guide uses them to sort a folder of photos and videos into
folders by year, country and city.

It uses [GoPhotoSort](https://github.com/billysbar/GoPhotoSort), a free command-line photo organizer. It
turns a folder like this:

```
Unsorted/
├── 20240620_101500.jpg
├── IMG_0412.jpg
├── IMG_0413.jpg
├── IMG_0587.jpg
├── IMG_1022.jpg
└── IMG_1031.jpg
```

into this:

```
Library/
├── 2023/
│   ├── france/paris/2023-05-14-0912-paris.jpg
│   ├── france/paris/2023-05-14-1540-paris.jpg
│   └── united-kingdom/london/2023-09-02-1105-london.jpg
└── 2024/
    ├── japan/kyoto/2024-04-06-0820-kyoto.jpg
    ├── japan/tokyo/2024-04-03-1830-tokyo.jpg
    └── June/2024-06-20-1015.jpg          ← no location, so sorted by date
```

## Before you start

- **Back up your photos.** Sorting *moves* them out of the folder they're in and
  renames them. You can [put them back](#undo-it), but a backup is safer.
- **Photos in the Apple Photos app** need exporting to a folder first. Use *File →
  Export → Export Unmodified Original*, which keeps the location in each file.
- **Install GoPhotoSort** (its command is `gophoto`) and exiftool by following
  [step 1 of Getting Started](../GETTING-STARTED.md#step-1-install-it-one-time-only).

## 1. Check that your photos have a location

Open Terminal and run this, with your own folder in place of
`~/Pictures/Unsorted`. It only reads the photos:

```
gophoto scan ~/Pictures/Unsorted
```

Look for these lines:

```
🗺️  GPS Processing Status:
  📷 Photos with GPS: 5 (placed by location)
  📷 Photos without GPS: 1 (placed by filename or date)
```

If a folder name has spaces, put quotes around it: `"/Volumes/My Drive/Unsorted"`.

## 2. See where each photo would go

`Library` is the folder for the sorted photos. It doesn't have to exist yet:

```
gophoto sort ~/Pictures/Unsorted ~/Pictures/Library --preview
```

Nothing is moved. You get a line for each photo:

```
📷 IMG_0412.jpg → 2023/france/paris/2023-05-14-0912-paris.jpg
📷 IMG_1022.jpg → 2024/japan/tokyo/2024-04-03-1830-tokyo.jpg
```

**About privacy:** your photos are never uploaded. For places that aren't in its
built-in list of about 200 cities, GoPhotoSort looks up the name with
OpenStreetMap, sending only the coordinates, rounded to about 110 m. Add
`--offline` to prevent that. Photos from other places are then sorted by filename
or date.

## 3. Sort the photos

Run it again without `--preview`:

```
gophoto sort ~/Pictures/Unsorted ~/Pictures/Library
```

- Videos go into the same kind of folders, inside `Library/VIDEO-FILES/`.
- iPhone and iPad screenshots go to `Library/screenshots/`.
- Exact duplicates among the photos you add go to the Trash. So do JPGs that are
  plain conversions of a HEIC photo beside them. Add `--no-cleanup` to skip this.

When you have more photos, run the same command with the same library. Photos it
already has aren't added twice.

## What happens to photos without a location

Many cameras don't record a location, and some apps remove it when a photo is
sent. GoPhotoSort then tries, in this order:

1. a place in the filename, such as `2020-01-15-london.jpg`;
2. photos in the library taken within three days, using the place of the one
   closest in time;
3. the date alone, giving a folder such as `2024/June/`.

The first two are good guesses, not certainties, so give those photos a quick
look. Photos with no location and no date stay in `Library/NO-GPS/` for you to
sort by hand. See [how a file is placed](../REFERENCE.md#how-a-file-is-placed) for
the details.

## Undo it

This puts the photos back where they were, under their old names:

```
gophoto undo ~/Pictures/Library
```

Duplicates in the Mac's Trash are listed, for you to put back with Finder.

## If something goes wrong

- **Lots of photos are in `NO-GPS`.** They have no location or date stored in
  them. If you exported or downloaded them, try again with the original files.
- **A photo is under a nearby town or a county, not the place you expected.** The
  name comes from OpenStreetMap, which doesn't have a town for every spot.
- **Anything else:** see [Troubleshooting](../REFERENCE.md#troubleshooting), or
  [every `sort` option](../REFERENCE.md#sort).

Want to show the sorted photos on a digital frame? See
[how to convert HEIC to JPG for a digital photo frame](heic-to-jpg-digital-photo-frame.md).
