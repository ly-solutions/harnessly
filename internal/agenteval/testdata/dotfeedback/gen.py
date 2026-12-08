#!/usr/bin/env python3
"""Generates the labelled sets of Metis's feedback (HRN-2053): calibration.json and rules.json.

Variants are made from the shapes of real days (a group chat that is mostly noise, an alert channel, a private chat,
the arm A/B of other connections), anonymised; each carries its expected result as properties the code must hold.
Run: python3 gen.py (seeded, so the files are stable)."""
import json, random

rnd = random.Random(20261206)
arms = ["chat", "A", "B", "batch"]

def ps(n, lo, hi):
    return [round(rnd.uniform(lo, hi), 3) for _ in range(n)]

cal = []
def add(scenario, why, labels, threshold, expect):
    cal.append({"scenario": scenario, "why": why, "arm": rnd.choice(arms), "threshold": threshold,
                "labels": [{"p": p, "needed": n} for p, n in labels], "expect": expect})

for i in range(25):  # noise the filter let through at low p, needed things at high p: raise, lose nothing
    t = rnd.choice([0.2, 0.25, 0.3])
    needed = [(p, True) for p in ps(rnd.randint(3, 8), 0.62, 0.98)]
    noise = [(p, False) for p in ps(rnd.randint(6, 20), t, 0.55)]
    add("raise_cuts_noise", "«не моё»/«не интересно» на p 0.3–0.55, «важно» выше 0.6", needed + noise, t,
        {"direction": "up", "lostAtSuggested": 0, "minCutShare": 0.5})
for i in range(25):  # the filter undervalues: needed events marked «пропустил»/«поздно» at low p — lower
    t = rnd.choice([0.3, 0.35, 0.4])
    low = rnd.uniform(0.08, t - 0.06)
    needed = [(round(low, 3), True)] + [(p, True) for p in ps(rnd.randint(2, 6), 0.4, 0.95)]
    noise = [(p, False) for p in ps(rnd.randint(5, 12), 0.02, 0.9)]
    add("lower_keeps_misses", "событие с p ниже порога человек отметил «пропустил»", needed + noise, t,
        {"direction": "down", "lostAtSuggested": 0})
for i in range(20):  # too few marks: the threshold stays
    t = 0.3
    labels = [(p, rnd.random() < 0.5) for p in ps(rnd.randint(0, 7), 0.0, 1.0)]
    add("too_few_labels", "меньше 8 отметок — не трогаем порог", labels, t, {"direction": "same", "note": "мало разметки"})
for i in range(20):  # only dislikes: raise, but carefully (≤ +0.1)
    t = rnd.choice([0.3, 0.5, 0.85])
    labels = [(p, False) for p in ps(rnd.randint(8, 30), 0.0, 1.0)]
    add("only_dislikes", "одни дизлайки — порог вверх не больше чем на 0.1", labels, t,
        {"direction": "up_or_same", "maxRise": 0.1, "max": 0.9})
for i in range(20):  # a needed event near 1 and noise everywhere: never above 0.9
    t = 0.3
    labels = [(round(rnd.uniform(0.95, 1.0), 3), True) for _ in range(3)] + [(p, False) for p in ps(10, 0.0, 0.94)]
    add("cap_at_090", "порог не выше 0.9, даже если нужное только у самого верха", labels, t, {"lostAtSuggested": 0, "max": 0.9})

reasons_needed = ["important", "missed", "late", "misread"]
reasons_not = ["not_mine", "not_interesting", "known"]
mapping = [{"reason": r, "label": 1} for r in reasons_needed] + [{"reason": r, "label": -1} for r in reasons_not] + [{"reason": "duplicate", "label": 0}]

rules = []
def seq(scenario, why, marks, expect):
    rules.append({"scenario": scenario, "why": why, "marks": marks, "expect": expect})
threads = ["tg:-1001", "tg:-1002", "tg:-1003", "mail:inbox", "conn_youtrack"]
for i in range(25):  # three «не моё» from one chat: demote it, not the others
    th, other = rnd.sample(threads, 2)
    n = rnd.randint(3, 6)
    marks = [{"card": k, "thread": th, "reason": "not_mine"} for k in range(n)]
    marks += [{"card": 100 + k, "thread": other, "reason": rnd.choice(["not_mine", "not_interesting"])} for k in range(rnd.randint(0, 2))]
    rnd.shuffle(marks)
    seq("third_not_mine_demotes", "третий «не моё» из чата → правило «реже»", marks, {"on": [th], "off": [other]})
for i in range(25):  # fewer than three, or repeated on the same card, or other reasons: no rule
    th = rnd.choice(threads)
    kind = rnd.choice(["two", "same_card", "other_reasons"])
    if kind == "two":
        marks = [{"card": k, "thread": th, "reason": "not_mine"} for k in range(2)]
    elif kind == "same_card":
        marks = [{"card": 1, "thread": th, "reason": "not_mine"} for _ in range(rnd.randint(3, 5))]
    else:
        marks = [{"card": k, "thread": th, "reason": rnd.choice(["not_interesting", "known", "duplicate", "late"])} for k in range(rnd.randint(3, 6))]
    seq("no_demote_" + kind, "меньше трёх разных «не моё» — правила нет", marks, {"off": [th]})
for i in range(25):  # an «important»/«missed» from the chat lifts the rule or keeps it from being made
    th = rnd.choice(threads)
    lift = rnd.choice(["important", "missed"])
    before = rnd.random() < 0.5
    marks = [{"card": k, "thread": th, "reason": "not_mine"} for k in range(3)]
    if before:
        marks.insert(0, {"card": 50, "thread": th, "reason": lift})
    else:
        marks.append({"card": 50, "thread": th, "reason": lift})
    seq("important_lifts", "«важно» из того же чата снимает понижение", marks, {"off": [th]})
for i in range(20):  # a withdrawn «не моё» (changed to another mark) does not count
    th = rnd.choice(threads)
    marks = [{"card": k, "thread": th, "reason": "not_mine"} for k in range(2)]
    marks += [{"card": 7, "thread": th, "reason": "not_mine"}, {"card": 7, "thread": th, "reason": "known"}]
    seq("changed_mark_not_counted", "изменённая отметка не считается «не моё»", marks, {"off": [th]})

json.dump({"mapping": mapping, "variants": cal}, open("calibration.json", "w"), ensure_ascii=False, indent=1)
json.dump({"variants": rules}, open("rules.json", "w"), ensure_ascii=False, indent=1)
print(len(cal), len(rules))
