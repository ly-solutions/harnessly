#!/usr/bin/env python3
"""The labelled set of the question queue (HRN-2047): queue.json. Made-up people and chats (no real names or companies).
Each variant is a sequence of steps at moments (ask, tick, reply, answer, wait) with what must come out: how many
questions each tick sends, the statuses of the questions, the answers and the knowledge. Run: python3 gen_queue.py"""
import json, random
from datetime import datetime, timedelta, timezone

R = random.Random(20261206)
MSK = timezone(timedelta(hours=3))
NAMES = ["Жорен", "Тиро", "Вальд", "Мирта", "Олдар", "Сенья", "Корвин", "Лиора", "Брен", "Эсви", "Тамир", "Ольхо"]
CHATS = ["Квант x Ладья", "Склад Борей", "Ремонт на Лесной", "Поход Карелия", "Клуб Фарватер", "Ярмарка Ольха"]
WHO = ["Кто такой {n} из чата «{c}»?", "{n} из «{c}» — это кто, партнёр или подрядчик?", "Кто {n} в «{c}», с чьей стороны?",
       "{n} писал в «{c}» про сроки — он у них главный?", "кто такой {n}? пишет в {c}", "Who is {n} in «{c}»?"]
PLAN = ["Встреча с {n} в пятницу в силе?", "Договор с {n} подписываем на этой неделе?", "{n} привезёт материалы сам?",
        "Поездку в «{c}» переносим на январь?", "Счёт {n} оплачиваем из общих?"]
DEFAULTS = ["организатор со стороны партнёра", "да, в силе", "подрядчик, решения не принимает", "переносим", "оплачиваем как обычно"]
TECH = ["Переподключи, пожалуйста, коннектор Telegram — не могу прочитать чат «{c}»", "Дай доступ к CRM, токен истёк",
        "Почта отдаёт 403, обновишь пароль?", "Не удалось прочитать канал «{c}» — дашь доступ к чату?", "Нужен API key календаря",
        "Подключи аккаунт Google, чтобы я видел встречи", "Авторизуй бота в «{c}»", "MCP трекера не отвечает — перезапустишь?",
        "OAuth для диска истёк, пройдёшь вход?", "webhook CRM не приходит, проверишь настройки?"]
NEAR = ["Подключится ли {n} к созвону в четверг?", "{n} даст доступ на объект в субботу?", "Ключи от склада у {n}?",
        "Логистику в «{c}» ведёт {n}?", "{n} подключается к проекту с января?", "Кто встречает {n} на вокзале?"]


def at(day, h, m):
    return datetime(2026, 12, day, h, m, tzinfo=MSK)


def iso(t):
    return t.isoformat()


def q(text, subject="", case="", urgent=False, default=None):
    return {"text": text, "subject": subject, "case": case, "urgent": urgent,
            "default": R.choice(DEFAULTS) if default is None else default, "why": "пригодится дальше", "tried": ["чат", "дела", "CRM"]}


def who(n=None, c=None):
    n, c = n or R.choice(NAMES), c or R.choice(CHATS)
    return R.choice(WHO).format(n=n, c=c), n


out = []


def add(scenario, steps, **expect):
    out.append({"scenario": scenario, "steps": steps, "expect": expect})


for i in range(24):  # two questions of one case merge into one item
    t0 = at(8 + i % 3, 10 + i % 6, R.choice([0, 7, 15]))
    a, n1 = who()
    b = R.choice(PLAN).format(n=R.choice(NAMES), c=R.choice(CHATS))
    gap = R.choice([1, 5, 12, 30, 40])
    add("merge_same_case", [{"at": iso(t0), "op": "ask", "q": q(a, n1, "dw_c1")},
                            {"at": iso(t0 + timedelta(minutes=gap)), "op": "ask", "q": q(b, "план " + str(i), "dw_c1")},
                            {"at": iso(t0 + timedelta(minutes=gap + 46)), "op": "tick"}],
        ticks=[1], status={"0": "merged", "1": "asked"})

for i in range(24):  # the same subject in other words, other cases: merged
    n = R.choice(NAMES)
    forms = [n, n.lower(), n.upper() + " ", " " + n + "!", n + " ?"]
    t0 = at(9, 9 + i % 8, 5)
    a = R.choice(WHO).format(n=n, c=R.choice(CHATS))
    b = R.choice(WHO).format(n=n, c=R.choice(CHATS))
    add("merge_same_subject", [{"at": iso(t0), "op": "ask", "q": q(a, R.choice(forms), "dw_a")},
                               {"at": iso(t0 + timedelta(minutes=3)), "op": "ask", "q": q(b, R.choice(forms), "dw_b")},
                               {"at": iso(t0 + timedelta(minutes=50)), "op": "tick"}],
        ticks=[1], status={"0": "merged", "1": "asked"})

for i in range(24):  # different subjects: one message, numbered
    k = 2 + i % 4
    names = R.sample(NAMES, k)
    t0 = at(10, 10 + i % 7, 0)
    steps = [{"at": iso(t0 + timedelta(minutes=j * 4)), "op": "ask", "q": q(who(n)[0], n, "dw_%d" % j)} for j, n in enumerate(names)]
    steps.append({"at": iso(t0 + timedelta(minutes=k * 4 + 46)), "op": "tick"})
    add("separate_one_message", steps, ticks=[k], status={str(j): "asked" for j in range(k)})

for i in range(24):  # at most three messages a day (MSK), the last kept for the evening
    d = 8 + i % 4
    late = i % 2 == 0  # the next day starts at midnight MSK, the night holds the queue till 9:00
    steps, ticks = [], []
    plan = [(9, 0, 1), (11, 0, 1), (13, 0, 0), (18, 10, 1), (19, 0, 0)]
    for j, (h, m, sent) in enumerate(plan):
        if (h, m) != (18, 10):
            steps.append({"at": iso(at(d, h, m)), "op": "ask", "q": q(who(NAMES[j])[0], NAMES[j] + str(i), "dw_%d" % j)})
            steps.append({"at": iso(at(d, h, m) + timedelta(minutes=50)), "op": "tick"})
        else:
            steps.append({"at": iso(at(d, h, m)), "op": "tick"})
        ticks.append(sent)
    if late:
        steps.append({"at": iso(at(d, 23, 59)), "op": "tick"}); ticks.append(0)
        steps.append({"at": iso(at(d + 1, 0, 5)), "op": "tick"}); ticks.append(0)
    steps.append({"at": iso(at(d + 1, 9, 1)), "op": "tick"}); ticks.append(1)
    add("daily_cap", steps, ticks=ticks)

for i in range(24):  # urgent goes at night at once, the rest waits for the morning
    urgent = i % 2 == 0
    h, m = R.choice([(23, 30), (1, 15), (6, 40), (22, 5)])
    day = 12 if h >= 12 else 13
    t0 = at(day, h, m)
    steps = [{"at": iso(t0), "op": "ask", "q": q(R.choice(PLAN).format(n=R.choice(NAMES), c=R.choice(CHATS)), "срочно " + str(i), "dw_u", urgent)},
             {"at": iso(t0 + timedelta(minutes=1)), "op": "tick"},
             {"at": iso(at(13, 8, 59)), "op": "tick"},
             {"at": iso(at(13, 9, 0)), "op": "tick"}]
    add("urgent_night", steps, ticks=[1, 0, 0] if urgent else [0, 0, 1])

for i in range(24):  # a question waits 45 minutes for company
    wait = [5, 10, 30, 44, 45, 46, 60, 120][i % 8]
    t0 = at(14, 11, 0)
    add("gather_window", [{"at": iso(t0), "op": "ask", "q": q(who()[0], "окно " + str(i), "dw_g")},
                          {"at": iso(t0 + timedelta(minutes=wait)), "op": "tick"}], ticks=[1 if wait >= 45 else 0])

for i in range(28):  # technical questions are never asked; near misses are
    t0 = at(15, 12, 0)
    tech = i % 2 == 0
    text = (R.choice(TECH) if tech else R.choice(NEAR)).format(n=R.choice(NAMES), c=R.choice(CHATS))
    add("technical_dropped", [{"at": iso(t0), "op": "ask", "q": q(text, "т" + str(i), "dw_t")},
                              {"at": iso(t0 + timedelta(minutes=50)), "op": "tick"}],
        ticks=[0 if tech else 1], status={"0": "dropped" if tech else "asked"})

REPLIES = [  # (questions, reply, answers by index or None when not matched)
    (1, "Да", {"0": "да"}), (1, "+", {"0": "да"}), (1, "ок", {"0": "да"}), (1, "нет, это подрядчик", {"0": "нет, это подрядчик"}),
    (1, "организатор от партнёра, главный по площадке", {"0": "организатор от партнёра, главный по площадке"}),
    (1, "ага", {"0": "да"}), (1, "yes", {"0": "да"}), (1, "Неа", {"0": "нет"}),
    (2, "ок", {"0": "да", "1": "да"}), (2, "1) да 2) нет", {"0": "да", "1": "нет"}), (2, "1) да\n2) нет", {"0": "да", "1": "нет"}),
    (2, "1. подрядчик\n2. переносим на январь", {"0": "подрядчик", "1": "переносим на январь"}),
    (2, "1 — да; 2 — нет", {"0": "да", "1": "нет"}), (2, "1)да\n2)нет", {"0": "да", "1": "нет"}), (2, "1: организатор\n2: да", {"0": "организатор", "1": "да"}),
    (2, "подрядчик\nда", {"0": "подрядчик", "1": "да"}), (2, "не знаю пока", None), (2, "3) да", None),
    (3, "1) да\n2) нет\n3) да", {"0": "да", "1": "нет", "2": "да"}), (3, "+", {"0": "да", "1": "да", "2": "да"}),
    (3, "1. yes\n3. нет", {"0": "yes", "2": "нет"}), (3, "да\nнет", None), (3, "да\nнет\nда", {"0": "да", "1": "нет", "2": "да"}),
    (3, "всё верно", {"0": "да", "1": "да", "2": "да"}), (2, "👍", {"0": "да", "1": "да"}),
]
for i, (k, reply, answers) in enumerate(REPLIES):
    t0 = at(16, 10, 0)
    names = R.sample(NAMES, k)
    steps = [{"at": iso(t0 + timedelta(minutes=j)), "op": "ask", "q": q(who(n)[0], n, "dw_r%d" % j)} for j, n in enumerate(names)]
    steps.append({"at": iso(t0 + timedelta(minutes=50)), "op": "tick"})
    steps.append({"at": iso(t0 + timedelta(minutes=70)), "op": "reply", "text": reply})
    exp = {"ticks": [k], "ack": answers is not None and len(answers) == k}
    if answers is not None:
        exp["answers"] = answers
        exp["status"] = {str(j): ("answered" if str(j) in answers else "asked") for j in range(k)}
    else:
        exp["status"] = {str(j): "asked" for j in range(k)}
    add("answers", steps, **exp)

for i in range(24):  # silence turns into the default after two days; a later answer replaces it
    t0 = at(17, 10, 0)
    n = R.choice(NAMES)
    d = R.choice(DEFAULTS)
    silent = [47, 49, 72][i % 3]
    steps = [{"at": iso(t0), "op": "ask", "q": q(who(n)[0], n, "dw_d", default=d)},
             {"at": iso(t0 + timedelta(minutes=46)), "op": "tick"},
             {"at": iso(t0 + timedelta(minutes=46, hours=silent)), "op": "tick"}]
    exp = {"ticks": [1, 0]}
    if silent < 48:
        exp["status"] = {"0": "asked"}
    elif i % 2 == 0:
        exp["status"] = {"0": "defaulted"}
        exp["knowledge"] = [{"subject": n, "contains": d, "confidence": 0.6}]
    else:
        steps.append({"at": iso(t0 + timedelta(hours=silent + 2)), "op": "answer", "q": 0, "text": "нет, он из подрядчиков"})
        exp["status"] = {"0": "answered"}
        exp["knowledge"] = [{"subject": n, "contains": "подрядчик", "confidence": 1}]
    add("default_after_silence", steps, **exp)

for i in range(24):  # what is known is not asked again; another subject is
    t0 = at(18, 10, 0)
    n, other = R.sample(NAMES, 2)
    again = i % 3 != 0
    steps = [{"at": iso(t0), "op": "ask", "q": q(who(n)[0], n, "dw_k1")},
             {"at": iso(t0 + timedelta(minutes=46)), "op": "tick"},
             {"at": iso(t0 + timedelta(minutes=60)), "op": "answer", "q": 0, "text": "организатор площадки"},
             {"at": iso(t0 + timedelta(hours=5)), "op": "ask", "q": q(who(n if again else other)[0], (n if again else other) + R.choice(["", " "]), "dw_k2")}]
    add("known_not_asked", steps, ticks=[1], status={"0": "answered", "1": "dropped" if again else "queued"})

for i in range(24):  # one open question per case: a second one waits for the answer
    t0 = at(19, 10, 0)
    other = i % 2 == 0
    steps = [{"at": iso(t0), "op": "ask", "q": q(who()[0], "первый " + str(i), "dw_w")},
             {"at": iso(t0 + timedelta(minutes=46)), "op": "tick"},
             {"at": iso(t0 + timedelta(minutes=90)), "op": "ask", "q": q(R.choice(PLAN).format(n=R.choice(NAMES), c=R.choice(CHATS)), "второй " + str(i), "dw_x" if other else "dw_w")}]
    add("one_per_case", steps, ticks=[1], status={"0": "asked", "1": "queued" if other else "dropped"})

json.dump({"seed": 20261206, "variants": out}, open(__file__.replace("gen_queue.py", "queue.json"), "w"), ensure_ascii=False, indent=1)
print(len(out), "variants")
