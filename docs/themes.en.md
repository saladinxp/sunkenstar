# Making a theme

[中文](themes.md)

A SunkenStar theme is called a style pack: a single `.css` file. There is nothing to compile and no forum code to change. An admin uploads it, visitors pick it from the appearance menu, and the admin can make it the default.

If you can change a few colors, you can make one. A little CSS takes you the rest of the way.

## Your first one in five minutes

1. Run a forum of your own to try things on, not a live one. [One command](../README.en.md#try-it-in-a-minute) is enough, on your own computer.
2. As an admin, open Site → Name and look → Style packs and choose “Download a template”. You get a `.css` file that installs as it is.
3. Open it in any text editor and change the block at the top:

   ```css
   /*
   Name: Night Sail
   Base: tide
   Author: You
   Version: 1.0
   About: Deep blue with an orange lamp
   URL: https://example.com
   */
   ```

4. Change some colors. `--l-` is for light mode, `--d-` for dark. Start with just the accent:

   ```css
   :root {
     --l-accent: #c2571a;  --l-on-accent: #ffffff;
     --d-accent: #ffb27a;  --d-on-accent: #24150f;
   }
   ```

5. Save, upload it on the Style packs page, and choose “Try it on”.

To change it again, save and upload once more. As long as the name is the same, it updates the pack instead of adding another.

To avoid uploading every time, try your CSS under Name and look → Custom CSS first and move it into the file when it's right. Or edit the page live in your browser's developer tools (F12) and copy the result back.

## The block at the top

It has to be the very first thing in the file.

| Field | Required | Notes |
|---|---|---|
| `Name` | yes | Up to 20 characters. Same name, same pack: uploading again updates it |
| `Base` | yes | One of `clean`, `muse`, `nano`, `tide`; see below |
| `Author` | no | Up to 40 characters |
| `Version` | no | Up to 20 characters |
| `About` | no | Up to 200 characters. This is what admins read when choosing |
| `URL` | no | Starts with `http://` or `https://`. The only place in the file where a web address is allowed |

### Which base to choose

What is on the page and where it sits comes from the base; the pack only changes how it looks. Try all four from the appearance menu and pick the closest to what you want.

| Base | Looks like |
|---|---|
| `tide` | The default. A familiar forum: one thread per row, a column on the right |
| `clean` | Navigation on the left, quiet reading in the middle |
| `nano` | Cards, good for sites with lots of pictures and videos |
| `muse` | Square corners, a big banner, plenty of atmosphere |

## Colors

Change these first and most pages follow. Each has a light value, `--l-name`, and a dark one, `--d-name`.

| Name | Used for |
|---|---|
| `bg` | The page background |
| `card` | Inputs, buttons and pop-up menus; the surface of cards is worked out from it too, see “Edges and depth” below |
| `soft` | Gray areas inside cards: quotes, code, tags |
| `line` | Dividers and borders, usually a bit transparent |
| `ink` `ink-2` `ink-3` | Text: body, secondary, faintest |
| `accent` | Buttons, links, whatever is selected |
| `on-accent` | Text on top of the accent; it must be readable |
| `accent-2` | A second accent for gradients and small decorations |
| `glow-a` `glow-b` | Two soft lights in the background; keep them faint |

Where you put them matters:

- Inside `:root { }`, visitors get your colors whichever palette they choose. Most themes want this.
- Inside `[data-theme="ice"] { }`, you replace that one palette only. The five are `ice` (the default), `rose` (Rose gold), `white`, `nebula` and `teal`.

If the admin has picked an accent color of their own, theirs wins over yours.

**When you use a color in a rule, leave out the `l-` and `d-`**: write `var(--card)`, `var(--ink)`, `var(--accent)` and light and dark take care of themselves. A hard-coded `#fff` or `black` will glare in the other mode. For status colors, use `--p-red`, `--p-green`, `--p-gold` and `--p-blue`.

For a lighter shade, mix one:

```css
background: color-mix(in srgb, var(--accent) 10%, var(--card));
```

## Edges and depth

Cards look like panels with a little thickness: a thin edge, a faint bright line along the top, a slightly heavier bottom edge, and a shadow outside. All of it is worked out from the colors above, so it follows your palette without any extra work. To change it, use these. Like colors, each has a light value (`--l-`) and a dark one (`--d-`):

| Name | Used for |
|---|---|
| `face` | The surface of a card. In light mode it is a touch darker than `card`; inputs, buttons and menus are the ones as bright as `card` |
| `dip` | Sunken areas inside a card, such as quotes and the bar under a form |
| `rim` | The edge of a card, and the color of its heavier bottom edge |
| `lit` | The bright line along the top. Lighter makes the relief stronger, darker makes it softer |
| `under` | The shadow outside a card, written as a `box-shadow` value |

```css
/* No depth or shadow, just the edge */
:root { --lift: none; }
```

Give your own cards the same treatment with `border: 1px solid var(--rim); background: var(--face); box-shadow: var(--lift);`. For a sunken groove, use `box-shadow: var(--well)`.

## Corners and fonts

| Variable | Used for |
|---|---|
| `--r` | Card corners |
| `--r-sm` | Corners of buttons, inputs and tags |
| `--sans` | Body text |
| `--display` | Headings |
| `--mono` | Code, numbers, times |
| `--num` | Large numbers |

Fonts have to be on the visitor's device already. List one for each system and end with `sans-serif` or `serif`:

```css
:root { --display: Charter, "Iowan Old Style", Georgia, serif; }
```

Fonts can't be loaded from the web, and browsers won't use a font written as `data:` either.

## Changing one part

Write selectors when variables aren't enough. All four bases have these:

| Selector | What it is |
|---|---|
| `.top` | The bar at the top |
| `.main` | The middle of the page |
| `.foot` | The footer |
| `.card` | Cards |
| `.btn` `.btn-primary` | Buttons, and the main one |
| `.board-tag` `.tag` | Board names and tags |
| `.t-title` | Thread titles in lists |
| `.topic-title` | The title on a thread page |
| `.post` `.post-head` `.post-foot` | A post, its header and its footer |
| `.md` | The text of a post |
| `.cm-list` `.cm-item` | Comments under a post |
| `.av` | Avatars |
| `.profile-cover` | The top of a profile |
| `body::before` | The page background; draw patterns and gradients here |

Each base has a few of its own: `.side` (navigation) and `.hero` (banner) in `clean`; `.m-hero` (banner) and `.m-side` (right column) in `muse`; `.n-card` (a card) in `nano`; `.tide-row` (a row) and `.tide-side` (right column) in `tide`.

Examples:

```css
/* Serif thread titles */
.t-title, .topic-title { font-family: var(--display); }

/* Fine dots across the page */
body::before {
  background: radial-gradient(circle, color-mix(in srgb, var(--accent) 22%, transparent) 1px, transparent 1.5px) 0 0 / 22px 22px;
  opacity: .5;
}

/* Dark mode only: a faint glow around cards. Cover "follow the system" too */
:root[data-mode="dark"] .card { box-shadow: 0 0 24px -12px var(--accent); }
@media (prefers-color-scheme: dark) {
  :root[data-mode="auto"] .card { box-shadow: 0 0 24px -12px var(--accent); }
}

/* Phones only */
@media (max-width: 640px) { .topic-title { font-size: 20px; } }
```

We try hard not to rename variables between versions; class names change now and then. **If a variable can do it, don't write a selector**, and your theme will last. Avoid `!important`.

### The gallery

The gallery (`/pics`) looks different in each of the four styles, so you start from whichever one your theme is based on. Colors and corners follow the variables above. To change more:

| Where | Variable | What it controls |
|---|---|---|
| `:root[data-sky][data-mode]` | `--n-bg` `--n-sky` | The page background, and the gradient on top of it |
| same | `--n-dots` | The stars in the sky; `none` removes them |
| same | `--n-ink` `--n-ink-2` | Text, secondary text |
| same | `--n-star` `--n-on` | Small stars and lines, the selected item |
| `.pics` | `--n` | Tiles per row, 2 to 5 |
| `.pics` | `--c` | Tile height divided by width; `1` is square |
| `.pics` | `--gap` | Space between tiles |
| `.pics` | `--shape` | Height divided by width of the picture itself. Only `clean` needs it, because the title takes the bottom of the tile; change it along with `--c` |

The first group needs the full `:root[data-sky][data-mode]`; plain `:root` won't override dark mode. Write `[data-mode="light"]` to change light mode only.

| Selector | What it is |
|---|---|
| `.pics-head` | The top block: title, description, Latest / Shuffle |
| `.pics-chart` | The drawing: star chart, radar dial, paper plane |
| `.pics-row` | The row of boards |
| `.pics-day` `.pics-date` | One day, and its date on the left |
| `.pic` `.pic.big` | A picture, a large one |
| `.pic-cap` | The title and name on a picture |
| `.wall` | The gallery on a profile; its tiles are also `.pic` |

For example, square tiles packed closer, and a dark green sky at night:

```css
.pics { --c: 1; --gap: 4px; }
:root[data-sky][data-mode="dark"] { --n-bg: #07140f; --n-sky: linear-gradient(#0f2c21, #07140f 900px); }
```

Leave `grid-area` and `position` on `.pic` alone: which picture goes where is worked out by the page. Set the number of columns on phones separately, inside `@media (max-width: 700px)`.

## Pictures

A pack can't load anything from another site; it won't install if it does. Two ways around that:

- **Small pictures and patterns**: make an SVG or a small WebP and put it in the CSS as `data:`:

  ```css
  .foot { background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='40' height='40'%3E%3Ccircle cx='20' cy='20' r='2' fill='%23888'/%3E%3C/svg%3E"); }
  ```

  Write `#` in colors as `%23`.

- **Large pictures**: the admin uploads them to the forum and puts the `/uploads/…` address in the file. Avoid this in a theme you share, since the address is different on every site. If you must, say which pictures to upload and which line to edit.

The whole file can be up to 400 KB.

Why so strict? CSS can load different pictures depending on what is on the page, which leaks what people see, bit by bit, and makes every visitor connect to the author's server.

## Before you share it

- [ ] Light, dark and follow-the-system all look right, and all text is readable. Body text needs a contrast of at least 4.5:1; your browser's developer tools will measure it
- [ ] No sideways scrolling on a phone (390 pixels wide)
- [ ] You've opened the home page, a board, a thread, the new thread page, a profile, search, login and the admin pages
- [ ] You've looked at quotes, code, tables, pictures, collapsed sections and polls inside a post
- [ ] Press Tab: you can see where the focus is. Don't remove `outline`
- [ ] Nothing the site needs is hidden, such as reporting, login, or the privacy policy in the footer
- [ ] Animation is light, and off for people who ask for that: `@media (prefers-reduced-motion: reduce)`
- [ ] On windows 2000 pixels and wider the whole page scales up by 1.1 to 1.5 (the factor is in `--z`). Divide by it wherever you use `vh` or `vw`: `calc(100vh / var(--z))`

## If it won't install

| Message | What to do |
|---|---|
| This isn't a style pack | The `/* Name: … */` block must come first, and `Name` can't be empty |
| The opening comment must say which style it is based on | `Base` can only be `clean`, `muse`, `nano` or `tide` |
| It loads something from another site | Look for `http`, `//` and `@import`. Addresses in comments count too, except in the top block |
| Too large | 400 KB at most; usually a picture |
| This file isn't UTF-8 text | Save it again as UTF-8 |

Uploaded but nothing changed? Refresh, and check that your theme is the one chosen in the appearance menu. If only the colors stay the same, the admin has probably picked an accent color of their own.

A broken theme can't lock you out: Name and look and Style packs never use it. Open `/admin/site/packs` and delete it.

## Sharing it

Give people the `.css` file. Forum posts don't accept `.css` attachments, so zip it first; whoever installs it unzips it. One thread per theme works best, with:

- The name, the version and which base it uses
- A screenshot each of light, dark and phone
- The `.zip`, or where to download it
- Which version of the forum you tested on
- Whether others may change it or use it commercially

When you update it, bump the version, replace the file in the same thread, and say what changed.
