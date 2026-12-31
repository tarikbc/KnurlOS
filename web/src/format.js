// Numbers and times in words. The page gets the time of the server with each
// answer, so a wrong clock on one side changes nothing.
import {t} from './ui.js'

const second = 1000, minute = 60 * second, hour = 60 * minute, day = 24 * hour

let ahead = 0 // how far the clock of the server is ahead of ours

export const setClock = now => { ahead = now - Date.now() }

// moment reads a time of the server. 0: there is none.
export const moment = text => Math.max(0, Date.parse(text) || 0)

const short = (n, whole = 9.95) => n >= whole ? String(Math.round(n)) : n.toFixed(1).replace('.0', '')

// size is for disks and files: 1 TB is 1,000 GB, as on the label of a disk.
export function size(bytes) {
  const units = ['MB', 'GB', 'TB']
  let n = bytes / 1e6, i = 0
  while (n >= 999.5 && i < 2) {
    n /= 1000
    i++
  }
  return n > 0 && n < 1 ? t('size.small') : `${short(n, i == 2 ? 99.95 : 9.95)} ${units[i]}`
}

// memory is for the memory of the server: 1 GB is 1,024 MB.
export function memory(bytes) {
  const gb = bytes / 2 ** 30
  return gb >= 1 ? `${short(gb)} GB` : `${Math.max(1, Math.round(gb * 1024))} MB`
}

export const whole = n => n.toLocaleString(t('locale'))

// long gives a length of time: "8 seconds", "2 hours".
export function long(ms) {
  if (ms < minute) return t('time.seconds', {n: Math.max(1, Math.floor(ms / second))})
  if (ms < hour) return t('time.minutes', {n: Math.floor(ms / minute)})
  if (ms < 2 * day) return t('time.hours', {n: Math.floor(ms / hour)})
  return t('time.days', {n: Math.floor(ms / day)})
}

export const ago = ms => ms < 2 * second ? t('time.now') : t('time.ago', {time: long(ms)})

// each gives the time between two runs: "hour", "day", "3 hours".
export function each(ms) {
  if (ms == hour) return t('time.each.hour')
  if (ms == day) return t('time.each.day')
  if (ms == 7 * day) return t('time.each.week')
  return long(ms)
}

const form = options => new Intl.DateTimeFormat(t('locale'), options)
const clock = form({hour: '2-digit', minute: '2-digit'}), date = form({day: 'numeric', month: 'long'}), year = form({day: 'numeric', month: 'long', year: 'numeric'})

// all joins words: "the apps, the jobs and the memory".
export const all = words => new Intl.ListFormat(t('locale')).format(words)

// on gives the day in words: "today", "yesterday", "28 December".
export function on(when) {
  const now = Date.now() + ahead, start = d => new Date(d).setHours(0, 0, 0, 0)
  const days = Math.round((start(now) - start(when)) / day)
  if (days == 0) return t('time.today')
  if (days == 1) return t('time.yesterday')
  if (days == -1) return t('time.tomorrow')
  return (new Date(when).getFullYear() == new Date(now).getFullYear() ? date : year).format(when)
}

// at gives the day and the time. Today it is only the time.
export const at = when => on(when) == t('time.today') ? clock.format(when) : t('time.at', {day: on(when), time: clock.format(when)})
