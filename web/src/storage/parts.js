// The storage pages share the panel's rows, controls and type.
import {note} from '../form.js'
import {size} from '../format.js'
import {h, led, t} from '../ui.js'

export const heading = text => h('h2', {}, text)
export const key = (text, onclick) => h('button', {type: 'button', class: 'key', onclick}, text)
export const notice = (text, light = 'warn') => h('p', {class: 'notice'}, led(light), h('span', {}, text))
export const name = d => [t('disk.name', {n: d.number}), d.partition && t('store.partition', {n: d.partition}), d.label].filter(Boolean).join(' · ')
export const ids = disks => disks.map(d => d.id)
export const copyName = k => t(`layout.${k - 1}`)
export const consequence = k => t(`store.loss.${k}`)
export const allow = (v, action) => v.inv.summary?.actions?.includes(action) ?? false
export const explain = code => {
  const text = t(`store.error.${code}`)
  return text.startsWith('store.') ? t('store.problem') : text
}

// The panel only displays labels from the current inventory. No paths or
// file names go into markup, the address bar or a button's event handler.
export function plate(disks) {
  return h('div', {class: 'plate'}, disks.map(d => h('div', {class: 'bay'},
    h('div', {class: 'line'}, h('bdi', {}, name(d)), h('span', {class: 'value'}, d.size ? size(d.size) : null, led(d.missing ? 'bad' : ''))),
    note([d.missing ? t('disk.away') : t(`store.state.${d.state}`), d.format].filter(Boolean).join(' · ')))))
}

export function choice(label, props, text, value) {
  const input = h('input', {type: 'checkbox', autocomplete: 'off', ...props})
  return h('label', {class: 'option'}, input, h('span', {class: 'words'}, h('bdi', {}, label), text && h('small', {}, text)),
    value && h('strong', {}, value))
}

// Every risky change needs its own affirmative check.
export function requireBackup(button) {
  const check = choice(t('store.backupDone'), {name: 'backup', onchange: e => { button.disabled = !e.target.checked }})
  button.disabled = true
  return [notice(t('store.backup')), check, button]
}
