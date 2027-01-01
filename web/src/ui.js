// The parts of the design system that the first screens use, and their motion.
import words from './words.js'

// t gives a text in the language of the panel. {name} becomes values.name.
// One thing can have other words than many: "job.files.one".
export const t = (key, values = {}) =>
  ((values.n == 1 && words[`${key}.one`]) || (words[key] ?? key)).replace(/\{(\w+)\}/g, (all, name) => values[name] ?? all)

// h makes an element. A child that is a string is always text, never HTML.
export function h(tag, props = {}, ...children) {
  const e = document.createElement(tag)
  for (const [name, value] of Object.entries(props)) {
    if (name in e) e[name] = value
    else e.setAttribute(name, value)
  }
  e.append(...children.flat(Infinity).filter(c => c != null && c !== false))
  return e
}

/* ---------- Motion ---------- */

export const still = matchMedia('(prefers-reduced-motion: reduce)')

export const wait = ms => new Promise(done => setTimeout(done, still.matches ? 0 : ms))

export const buzz = pattern => navigator.userActivation?.hasBeenActive && navigator.vibrate?.(pattern)

// spring moves a number. k is the stiffness. z is the damping: with 1 it never
// passes its value, so a gauge does not lie.
export function spring({from, to, v = 0, k = 170, z = 1, on}) {
  return new Promise(done => {
    if (still.matches || document.hidden) {
      on(to)
      return done()
    }
    const c = 2 * z * Math.sqrt(k)
    let x = from, last = performance.now()
    const step = now => {
      let left = Math.min(.05, (now - last) / 1000)
      last = now
      while (left > 0) {
        const dt = Math.min(left, 1 / 240)
        v += (-k * (x - to) - c * v) * dt
        x += v * dt
        left -= dt
      }
      if (Math.abs(x - to) < .002 && Math.abs(v) < .02) {
        on(to)
        return done()
      }
      on(x)
      requestAnimationFrame(step)
    }
    on(x)
    requestAnimationFrame(step)
  })
}

/* ---------- Pictures. These texts are ours, so they can be HTML. ---------- */

export function picture(html) {
  const e = document.createElement('template')
  e.innerHTML = html
  return e.content.firstElementChild
}

document.body.append(picture(`<svg class="defs" width="0" height="0" aria-hidden="true"><defs>
<linearGradient id="klit" x1=".18" y1=".08" x2=".8" y2=".95"><stop offset="0" stop-color="#fff" stop-opacity=".5"/><stop offset=".36" stop-color="#fff" stop-opacity=".04"/><stop offset=".62" stop-color="#000" stop-opacity=".1"/><stop offset="1" stop-color="#000" stop-opacity=".62"/></linearGradient>
<linearGradient id="kface" x1=".2" y1="0" x2=".75" y2="1"><stop offset="0" stop-color="#3c4043"/><stop offset=".55" stop-color="#232628"/><stop offset="1" stop-color="#191b1d"/></linearGradient>
<radialGradient id="kspec" cx=".34" cy=".2" r=".5"><stop offset="0" stop-color="#fff" stop-opacity=".26"/><stop offset="1" stop-color="#fff" stop-opacity="0"/></radialGradient></defs></svg>`))

// A thumbscrew. The knurl and the cross turn. The light stays where the lamp is.
export function knob(teeth = 26) {
  let knurl = ''
  for (let i = 0; i < teeth; i++) {
    const a = i / teeth * Math.PI * 2, at = r => `${(50 + r * Math.cos(a)).toFixed(2)} ${(50 + r * Math.sin(a)).toFixed(2)}`
    knurl += `M${at(41)}L${at(47.5)}`
  }
  return picture(`<span class="knob" aria-hidden="true"><svg class="turn" viewBox="0 0 100 100"><circle class="k-rim" cx="50" cy="50" r="50"/><path class="k-teeth" d="${knurl}"/><circle cx="50" cy="50" r="37.5" fill="url(#kface)"/><path class="k-cross2" d="M50 37.5v28M37.5 51.5h28"/><path class="k-cross" d="M50 37v26M37 50h26"/></svg><svg viewBox="0 0 100 100"><circle cx="50" cy="50" r="45.5" fill="none" stroke="url(#klit)" stroke-width="9"/><circle class="k-ring" cx="50" cy="50" r="37.5"/><circle cx="50" cy="50" r="37" fill="url(#kspec)"/></svg></span>`)
}

export const turn = (knob, angle) => knob.querySelector('.turn').style.transform = `rotate(${angle.toFixed(3)}rad)`

export const led = (state = '') => h('i', {class: `led ${state}`, 'aria-hidden': 'true'})

export const arrow = () => picture('<svg class="arrow" viewBox="0 0 7 12" aria-hidden="true"><path d="m6 1-5 5 5 5"/></svg>')

/* ---------- The name of the panel with its screw ---------- */

export const mark = () => h('div', {class: 'mark'}, knob(30), h('span', {}, 'KnurlOS'))

// The screw opens: one and a half turns.
export const opens = mark => spring({from: 0, to: -3 * Math.PI, k: 90, on: a => turn(mark, a)})

// It does not open: the screw rattles.
export const rattles = mark => spring({from: 0, to: 0, v: 14, k: 900, z: .16, on: a => turn(mark, a)})

/* ---------- Steps: a slot with a screw that travels ---------- */

let travelled = 0 // so that the screw starts where it was on the screen before

export function steps(n, all) {
  const end = knob()
  const slot = h('span', {class: 'slot', 'aria-hidden': 'true'}, h('span', {class: 'rail'}), knob(), end)
  const draw = part => {
    slot.style.setProperty('--at', part) // the styles find the place, so it is right at each width
    turn(end, part * slot.offsetWidth / 13)
  }
  const from = travelled
  travelled = n / all
  draw(from)
  requestAnimationFrame(() => spring({from, to: n / all, k: 90, on: draw}))
  const e = h('div', {class: 'steps'}, slot, h('span', {class: 'small'}, t('setup.step', {n, all})))
  e.take = () => {} // a new answer of the server does not stop the screw
  return e
}

/* ---------- A screen ---------- */

export const wide = matchMedia('(min-width: 860px)')

// show puts a screen in place of the one before. The focus goes to the title, so
// a screen reader reads it. On a computer it goes to the first field. On a phone
// it does not, because the keyboard would cover half of the screen.
export function show({top, title, lead, light, extra, body}, way = '') {
  const name = h('h1', {tabIndex: -1}, title)
  document.querySelector('#app').replaceChildren(h('main', {class: `page ${way}`},
    h('header', {}, top, name, lead && h('p', {class: 'lead'}, light && led(light), h('span', {}, lead)), extra),
    body))
  document.title = `${title} | KnurlOS`
  scrollTo(0, 0)
  const field = wide.matches && document.querySelector('#app input')
  ;(field || name).focus({preventScroll: true})
}
