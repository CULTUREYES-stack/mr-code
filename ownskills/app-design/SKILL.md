---
name: app-design
description: The look and feel of an app or website. Use when building or changing screens, or when the owner says it looks plain, old or ugly, or wants it beautiful, modern or professional - frontend, UI and UX, visual design system, brand and logo, colors, typography, navigation, layout, Arabic and right-to-left, motion.
paths: "*.{html,css,scss,less,jsx,tsx,vue,svelte,astro,storyboard,xib}, **/screens/**, **/components/**, **/res/layout/**"
---
# App design

## 1. Know whose product it is
- Read what the owner has: a logo, colors, a site, photos, the words they use. What exists is kept unless they want it changed.
- Know who uses it, where, on what device and in which language first.
- What is missing and only the owner knows (the feeling they want, a product they like and why), ask in the chat, two or three questions at most.

## 2. Settle the direction, before any screen
Open brand.md in this skill, and arabic.md when any user reads Arabic or another right-to-left language. Then write down, in the design the owner approves:
- **The idea:** one sentence that could not be said of another product in the same field.
- **Colors:** four to six, named by their job (background, text, action, warning), each with its value, for light and dark when both exist.
- **Type:** the typeface for each language, the sizes in use, and the weight of each.
- **Space and shape:** one spacing step, one or two corner sizes, how depth is shown.
- **Pictures:** where they come from, what they show, how they are treated.
- **The one memorable thing.** Everything around it stays quiet.
In the design, show the owner one real screen in that direction.

## 3. Settle the way through
Open navigation.md. Name every screen, how a person gets to it and back, and what is always in reach. Screens stitched together with links are not navigation.

## 4. Build from one place
- Colors, type and spacing live in one file or theme, and every screen takes them from there. A value typed into a screen is a fault.
- Use the components the project already has. Make a new one only when none fits.
- Real words and real pictures. No filler text, no invented numbers, reviews or customers.
- Each screen has all its states: loading, empty, error, no connection, too long a text, and done.

## 5. Look at it, as the person who will use it
Open screens.md and go through it with look_at_app or the browser. A design is judged from the picture of the screen, never from its code. Fix what you see, look again, and show the owner the pictures.

## Signs that nobody chose
Any of these may be right for a product. When you cannot say why it is there, change it.
- One font everywhere, in its default sizes; every title centered.
- A purple or blue gradient behind a title, three equal cards with an icon each, the same corner and the same shadow on everything.
- Emoji used as icons, small labels in capitals above every title.
- Everything fades in as you scroll.
- A page that would still make sense with another company's name on it.
