// The answers of the server. The page asks every 10 seconds, only while somebody
// looks at it. Each answer also proves that the server lives.
import {remember} from './phone.js'
import {call} from './api.js'
import {lost} from './form.js'
import {moment, setClock} from './format.js'

const each = 10e3, soon = 3e3 // between two questions, and after one without an answer
const patience = 25e3          // an older answer says nothing about now
const oneTry = 12e3, wakes = 8e3

let frame = null               // {draw, tick, out}, while somebody is signed in
let server = null              // the last good answer
let last = 0, mark = 0         // when it came, by the clock and by performance.now()
let fault = null               // the bad answer after it
let waits = 0                  // since when we wait for an answer, by performance.now()
let question = null, round = 0 // an answer to an old question does not count
let next, beat, quick

const visible = () => document.visibilityState == 'visible'

// since gives the age of the last answer. Each clock alone can be wrong: one stops
// while the phone sleeps, and the other can be set back. Then nobody knows the age.
function since() {
  const clock = Date.now() - last, awake = performance.now() - mark
  return Math.max(clock, awake, clock < -soon ? patience + 1 : 0)
}

// now says what the screen may show:
// "good": the answer is fresh. "wait": it is old or there is none, and a new one comes.
// "blind": the panel answers, but it cannot see the server. "lost": no answer.
export function now() {
  const age = since(), gone = fault && lost(fault)
  let mode = 'good'
  if (fault && !gone) mode = 'blind'
  else if (age > patience) mode = gone || waits && performance.now() - waits > wakes ? 'lost' : 'wait'
  return {server, age, mode, why: gone || lost({status: 0})}
}

// ask gives true if there was a good answer. fresh is for a question that must
// not take the answer of an older one.
export function ask(fresh) {
  if (question && !fresh) return question
  clearTimeout(next)
  waits ||= performance.now()
  const mine = ++round
  return question = call('/api/server', null, oneTry).then(answer => {
    if (mine != round || !frame) return false
    question = null
    if (answer.status == 401) {
      frame.out()
      return false
    }
    if (answer.ok) {
      server = answer.data
      remember(server)
      server.now = moment(server.now)
      setClock(server.now)
      last = Date.now()
      mark = performance.now()
      fault = null
      waits = 0
    } else fault = answer
    plan(answer.ok ? each : soon)
    frame.draw()
    return answer.ok
  })
}

function plan(ms) {
  clearTimeout(next)
  if (visible()) next = setTimeout(ask, ms)
}

// often asks only for the safe address, while the gate works on it.
export function often(yes) {
  if (!yes) return quick = clearTimeout(quick)
  quick ??= setTimeout(async () => {
    const answer = visible() && await call('/api/address', null, oneTry)
    quick = undefined
    if (!frame || !server) return
    if (answer.ok) server.address = answer.data
    frame.draw()
  }, 2000)
}

// look starts and stops with the eyes of the person.
function look() {
  clearTimeout(next)
  clearInterval(beat)
  if (!frame || !visible()) return
  beat = setInterval(() => frame.tick(), 1000)
  const age = since()
  if (age < each) return plan(each - age)
  // A question from before the sleep may never get an answer.
  fault = null
  waits = 0
  ask(true)
  if (server) frame.draw()
}

export function start(f) {
  frame = f
  look()
}

// stop also forgets the server: after the sign-out nothing of it stays.
export function stop() {
  frame = server = fault = question = null
  last = waits = 0
  round++
  often(false)
  look()
}

document.addEventListener('visibilitychange', look)
addEventListener('pageshow', event => event.persisted && look())
addEventListener('online', () => frame && fault && ask(true))
