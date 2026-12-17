# Install on your phone

PagerArchive can go on your phone's home screen and open like an app, full screen, without the browser's bar. It's still the same site: nothing to download from an app store, and it's always the version your server runs.

## Android (Chrome)

1. Open your PagerArchive address in Chrome and sign in.
2. Tap Chrome's menu (⋮), then **Install app** (on some phones, **Add to home screen**, then **Install**).
3. Open PagerArchive from the home screen or the app drawer.

## iPhone and iPad (Safari)

1. Open your PagerArchive address in Safari.
2. Tap **Share** (the square with an arrow), then **Add to Home Screen**, then **Add**.
3. Open PagerArchive from the home screen and sign in. An app on the home screen keeps its own sign-in, apart from Safari's, so you sign in once there too.

## Notifications

PagerArchive can tell your phone about new jobs for the brigades you choose, and about large events. **They're sent a minute late on purpose** (your admin may have set longer), so don't rely on them for turnout: use your pager or your brigade's alerting app.

**No Notifications in your menu?** They're being tried out, so only some people have them until an admin of your PagerArchive opens them to everyone.

1. Open **Account → Notifications**.
2. Tap **Add** and look up a brigade by its capcode, name or agency. Each shows about how many a day it would have sent last week. Add as many as you like, then **Done**.
3. Turn on **On this phone**, then choose **Allow** when your phone asks. Turn on **Large events** too if you want those.

On an **iPhone or iPad** (iOS 16.4 or later), add PagerArchive to your home screen first (above) and do this from there: Safari itself can't have them. On Android and on a computer, the browser can have them without installing anything.

- **Your list is your account's**, so it's the same on every device. Each phone or browser is turned on by itself, up to 10.
- **You get** one for each Emergency job, however many pages or brigades it has, with the brigade's name, the type of job, the suburb and the time. Tap it for the job. They never show the street address, the page's text or the capcode. A large event sends one, when it opens.
- **Signing out** turns that phone off, so the next person to use it doesn't get yours. So does not opening PagerArchive on it for 30 days. About 3 days before that, in the daytime, it gets one last notification saying when they stop: open PagerArchive and they carry on. After that, sign in and turn it on again.
- **Not getting any?** Check **On this phone** is on, the brigade isn't paused, and your phone's own settings (Focus, Do Not Disturb, battery saving) let PagerArchive through. They're best effort: one that can't be sent within 15 minutes isn't sent.
- **If notifications are blocked**, only you can allow them: the page says where.

**What your phone's maker can see.** Notifications reach a phone through its browser maker's push service: Apple's for an iPhone, Google's for Chrome, Mozilla's for Firefox. PagerArchive encrypts each one so that only your browser can read it, and makes them all the same length. The push service can see that your PagerArchive server sent your phone something, and when. It can't see what it says, which brigade or job it's about, or your PagerArchive account. On your phone, notifications show on the lock screen unless you've set them not to.

## Good to know

- **Signing in** takes you to the sign-in page on its own address and back. On Android it opens over the app with a bar showing its address; on iPhone, inside the app.
- **Signing out** signs you out of PagerArchive and of the sign-in service on that phone, and comes back to PagerArchive's sign-in page, so opening the app again asks you to sign in. Anything else on that phone's browser that signs in through the same sign-in service asks again too. If the sign-in service can't be reached just then, the page says so: you're signed out of PagerArchive, but the next sign-in may not ask for your password.
- **Updates** come by themselves: when your server is upgraded, the app loads the new version the next time you open a page in it.
- **Offline**, the app says "You're offline" and shows nothing else. PagerArchive keeps nothing from the archive on your phone: only the app itself (its code and icons).

For whoever runs the server: installing needs HTTPS, which the reverse proxy gives ([deploying](deploy.md#reverse-proxy)).
