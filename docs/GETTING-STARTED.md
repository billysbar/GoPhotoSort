# Getting Started with GoPhotoSort

This guide assumes you have never used the Terminal before. It takes about ten
minutes.

## What it does

You give GoPhotoSort a folder full of jumbled photos and videos, such as a
phone backup, a camera memory card or an old "Photos" folder. It **moves** them
into a tidy library arranged by **year → country → city**:

```
Library/
  2024/
    spain/
      barcelona/
        2024-06-14-1430-barcelona.jpg
  VIDEO-FILES/
    2024/spain/barcelona/...
  screenshots/       ← iPhone and iPad screenshots are kept apart
  NO-GPS/            ← anything still unplaced at the end, for you to look at
```

To work out the place, it reads the GPS location your phone saves inside each
photo. If there isn't one, it looks for a place name in the filename, then at
photos taken around the same day, and finally uses just the date.

---

## ⚠️ Two important things first

1. **Back up your photos.** GoPhotoSort *moves* your files (it does not copy
   them), and moves duplicate copies to the Trash. Copy your photos to a
   second drive before your first run.
2. **Always preview first.** Add `--preview` to a command and it shows what it
   *would* do without touching anything.

---

## Step 1: Install it (one time only)

### On a Mac

1. Open **Terminal**: press `⌘ Space`, type *Terminal* and press Enter.
2. Install **Homebrew**, a free tool for installing programs, by following the
   one-line instructions at <https://brew.sh>. Skip this if you already have it.
3. Install **exiftool**, which GoPhotoSort uses to read the dates and
   locations inside photos. Paste this and press Enter:
   ```
   brew install exiftool
   ```
4. Download GoPhotoSort (its command is `gophoto`) from the
   [Releases page](https://github.com/billysbar/GoPhotoSort/releases). Pick the
   file ending in `darwin_arm64.tar.gz` for Apple Silicon (M1/M2/M3/M4) Macs, or
   `darwin_amd64.tar.gz` for older Intel Macs.
5. Double-click the downloaded file to unpack it. Then, in Terminal, run these
   four lines one at a time. They move the program into place and tell macOS
   it's OK to run:
   ```
   cd ~/Downloads/gophoto_*_darwin_*/
   sudo mkdir -p /usr/local/bin
   sudo mv gophoto /usr/local/bin/
   xattr -c /usr/local/bin/gophoto
   ```
   (`sudo` asks for your Mac password. Nothing appears on screen while you
   type it; that's normal.)

### On Linux

```
sudo apt install libimage-exiftool-perl
```
Then download the `linux` file from the Releases page, unpack it, and move
`gophoto` into `/usr/local/bin`.

### Check it worked

```
gophoto --version
```
It should print the version, something like `gophoto 1.0.0`.

---

## Step 2: The easy way, letting it ask you questions

Type:
```
gophoto
```
and press Enter. It asks two questions:

1. **Where are your photos now?** Drag the folder from Finder into the Terminal
   window and its location is typed in for you. Press Enter.
2. **Where should the sorted library go?** Drag in a folder, or type a new name
   such as `~/Pictures/Library`, and press Enter.

It then shows you a **preview**. If you're happy with it, answer **y** to do
it for real.

That's it. You're done. 🎉

---

## Step 3 (optional): Typing the command yourself

```
gophoto sort ~/Desktop/PhonePhotos ~/Pictures/Library --preview
```

Read what it says. If it looks right, run the same thing **without**
`--preview`:

```
gophoto sort ~/Desktop/PhonePhotos ~/Pictures/Library
```

> 💡 **Folder names with spaces need quotes:**
> `gophoto sort "/Volumes/My Drive/Old Photos" ~/Pictures/Library`
>
> 💡 `~` is a shortcut for your home folder (e.g. `/Users/yourname`).

**Adding more photos later?** Run the same command again with the new folder
and the *same* library. Photos that are already in the library are recognised
and skipped, so you won't get duplicates.

---

## Other handy commands

| I want to… | Type this |
|------------|-----------|
| See what's in a folder (changes nothing) | `gophoto scan ~/Desktop/PhonePhotos` |
| Remove duplicate photos | `gophoto dedupe ~/Pictures/Library --preview`, then again without `--preview` |
| Turn iPhone HEIC photos into normal JPEGs | `gophoto convert ~/Pictures/iPhone ~/Pictures/JPEG` |
| Put everything back after a sort | `gophoto undo ~/Pictures/Library` |
| Stop it using the internet for place names | add `--offline` to any command |
| See all the commands | `gophoto help` |
| See everything one command can do | `gophoto help sort` |

---

## Common questions

**My digital photo frame doesn't show my iPhone photos.**
iPhones save photos in a format called HEIC, which many frames can't read. Make
JPEG copies of one trip like this:
```
gophoto convert ~/Pictures/Library/2024/japan ~/Pictures/Frame
```
Then copy the `Frame` folder to the frame's memory card or USB stick. Your
originals aren't changed.

**It asks me "where is this?" about a place.**
Sometimes the location name is unclear. Type the country and city, and it
remembers your answer for next time. Add `--yes` to skip these questions; those
photos go into `NO-GPS/` instead.

**What's in the `NO-GPS` folder?**
It's a waiting area. Photos without a GPS location go there first, and then
GoPhotoSort tries to work out where they belong. For example:

- Your phone took a photo in Barcelona at 2:00 pm. Your camera, which has no
  GPS, took `DSCF1234.jpg` at 2:20 pm. The camera photo waits in `NO-GPS`, then
  moves to `spain/barcelona` because the phone photo was taken closest in time.
- `scan.jpg` has no location and no date, so there is nothing to go on. It
  stays in `NO-GPS`.

Don't worry if you see lots of files there while it's running. When it has
finished, sort whatever is left by hand.

**My photos are in the Apple Photos app. Can it sort those?**
Not directly. GoPhotoSort stays out of the Photos library, because moving files out
of it would break it. In Photos, select the pictures and choose
*File → Export*, then sort the folder you exported to.

**Why are my screenshots in a separate folder?**
They aren't photos of a place, so they would clutter your trips. iPhones and
iPads mark screenshots inside the file, and GoPhotoSort moves those to
`screenshots/` without renaming them. For example, `IMG_0533.PNG` becomes
`screenshots/IMG_0533.PNG`. Screenshots from other devices don't have the mark,
so they are sorted like ordinary photos.

**Does it upload my photos?**
**No. Your photos never leave your computer.** To find a place name it sends
only the GPS *coordinates* (rounded to about 110 m) to OpenStreetMap's free
lookup service, and it tells you so before your first sort. To avoid even that, add `--offline`. It then uses its built-in
list of about 200 cities and sorts the rest by filename or date.

**I pressed Ctrl+C by accident.**
That's fine. It finishes the file it's on and stops safely. Run the same
command again to carry on.

**It says "exiftool not found".**
Go back to Step 1 and install exiftool.

**It says a folder "does not exist" but I can see it.**
If you typed a `gophoto sort …` command, the folder name probably has a
space in it. Put the whole path in quotes. (When `gophoto` asks you
questions, dragging the folder in or typing it with or without quotes all
work.)

**Can I undo it?**
Yes. Give `undo` the library folder you sorted into:

```
gophoto undo ~/Pictures/Library
```

It asks before moving anything, and puts the photos back where they were, under
their old names. Duplicates that went to the Mac's Trash are listed, so you can
put them back with Finder. Still back up first: undo can't bring back a photo
that was permanently deleted.
