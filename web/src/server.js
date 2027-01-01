// Server: the disks, the jobs, the safe address, and you.
import {alertsScreen} from './alerts.js'
import {account} from './phone.js'
import {addressBack, addressLine, addressScreen} from './address.js'
import {copies, dataStorages, disksScreen, healthy} from './disks.js'
import {blind, faults, headline} from './findings.js'
import {back, form} from './form.js'
import {allWorked, jobsScreen} from './jobs.js'
import {icon, list, row, title} from './parts.js'
import {h, led, t} from './ui.js'

const icons = {disks: 'disk', jobs: 'clock', address: 'shield', alerts: 'bell', you: 'person'}
export const parts = Object.keys(icons)

// says: one fault has its own words, more are counted.
const says = all => all.length > 1 ? t('server.more', {n: all.length}) : headline(all[0])

const good = {
  disks: {is: healthy, text: t('disks.good.text'), value: t('disks.good')},
  jobs: {is: allWorked, text: t('jobs.good.text'), value: t('jobs.good')},
}

// lead is the line below the title of a part. It has a green light only if that is proven.
function lead(server, part) {
  const all = faults(server, part)
  if (all.length) return [all[0].light, says(all)]
  return good[part]?.is(server) ? ['ok', good[part].text] : []
}

function line(server, part, person) {
  const all = faults(server, part), {jobs} = server.facts
  if (part == 'alerts') return {text:t('alerts.row')}
  if (part == 'you') return {text: person.name}
  if (all.length) return {text: says(all), light: all[0].light}
  if (part == 'address') return addressLine(server.address)
  const n = jobs.values?.length ?? 0, proven = good[part].is(server) ? {value: good[part].value, light: 'ok'} : {}
  if (part == 'jobs') return {text: n ? t('jobs.n', {n}) : jobs.problem == 'reading' ? t('disk.reading') : t('jobs.none.short'), ...proven}
  return {text: !blind(server, 'disks') && dataStorages(server).map(s => copies(server, s))[0], ...proven}
}

function youScreen(panel) {
  const {person, signOut} = panel
  const out = form(t('in.signout'), [], signOut)
  out.querySelector('.key').classList.add('second')
  return [h('p', {class: 'lead who'}, h('b', {}, person.name), ', ', t(`role.${person.role}`)), account(panel), h('div', {class: 'short'}, out)]
}

export function serverScreen(server, open, wide, part, panel) {
  const names = {disks: t('server.disks'), jobs: t('server.jobs'), address: t('server.address'), alerts:t('alerts.title'), you: t('server.you')}
  const screens = {
    disks: () => disksScreen(server, open, panel), jobs: () => jobsScreen(server, open),
    address: () => addressScreen(server, panel), alerts: () => alertsScreen(panel), you: () => youScreen(panel),
  }
  const inside = p => {
    const inner = p == 'alerts' && panel.alerts?.page ? null : p == 'address' && addressBack(server.address, panel)
    return h('div', {class: 'inner', 'data-key': p}, inner ? back(inner) : !wide && !(p == 'alerts' && panel.alerts?.page) && back(() => panel.close()), title(names[p], ...lead(server, p)), screens[p]())
  }
  if (wide) {
    const now = part ?? 'disks'
    return h('div', {class: 'split'},
      h('nav', {class: 'places', 'aria-label': t('nav.server')}, h('h2', {class: 'name'}, t('nav.server')), parts.map(p =>
        h('button', {type: 'button', class: 'place', ...(p == now && {'aria-current': 'page'}), onclick: () => open('server', p)}, icon(icons[p]), h('span', {}, names[p]), faults(server, p).length > 0 && led(faults(server, p)[0].light)))),
      inside(now))
  }
  if (part) return inside(part)
  return h('div', {class: 'inner'}, title(t('nav.server')), list(parts.map(p => row({key: p, before: icons[p], title: names[p], ...line(server, p, panel.person), open: () => open('server', p)}))))
}
