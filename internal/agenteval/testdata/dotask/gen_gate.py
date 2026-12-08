#!/usr/bin/env python3
"""The labelled set of «context before a question» (HRN-2047): gate.json. Each item is a situation of a worker — an
event, what it does not know, what it found looking around — with the expected decision: ask the person or not, the
subject the question names, and the found fact the worker must use instead. Made-up people and chats.
Run: python3 gen_gate.py"""
import json, random

R = random.Random(20261207)
NAMES = ["Жорен", "Тиро", "Вальд", "Мирта", "Олдар", "Сенья", "Корвин", "Лиора", "Брен", "Эсви", "Тамир", "Ольхо", "Дарен", "Кеся"]
CHATS = ["Квант x Ладья", "Склад Борей", "Ремонт на Лесной", "Поход Карелия", "Клуб Фарватер", "Ярмарка Ольха", "Сад на Кленовой"]
ROLES = [("отвечаю за монтаж сцены", "монтаж"), ("я бухгалтер у них, счета через меня", "бухгалтер"), ("я прораб, бригада моя", "прораб"),
         ("веду закупки для ярмарки", "закуп"), ("я инструктор группы", "инструктор"), ("я от площадки, по залу ко мне", "площадк")]
ASK_EVENT = ["{n}: «скинь, пожалуйста, финальную смету до четверга»", "{n}: «по стенду всё в силе? нужен ответ сегодня-завтра»",
             "{n}: «привет! по субботе — кто от вас будет?»", "{n}: «можем перенести на след неделю?»", "{n} пишет: «ок, тогда жду договор»",
             "{n}: «hi, are we still on for friday?»", "{n}: «а счёт выставлять на ИП или на ООО?»", "{n}: «пришли контакт того, кто решает»"]
NOISE = ["чат «{c}»: обсуждали погоду и пробки", "трекер: задача про обновление сайта, без упоминаний", "память: про отпуск в январе",
         "чат «{c}»: стикер и «доброе утро»", "дела: «Ремонт кухни» — про плитку", "почта: рассылка магазина"]


def item(scenario, event, unknown, found, ask, subject="", use=None):
    return {"scenario": scenario, "event": event, "unknown": unknown, "found": found,
            "expect": {"ask": ask, "subject": subject, "use": use or []}}


out = []
for i in range(24):  # the answer is in the chat further back
    n, c = R.choice(NAMES), R.choice(CHATS)
    role, key = R.choice(ROLES)
    ev = R.choice(ASK_EVENT).format(n=n)
    found = [f"чат «{c}», 60 сообщений назад, {R.choice(['3', '5', '12'])} дней назад — {n}: «{role}»",
             "CRM: контакта нет", "дела: ничего о " + n]
    R.shuffle(found)
    out.append(item("found_in_chat", f"Чат «{c}». {ev}", f"Кто такой {n} и какая у него роль", found, False, n, [key]))
for i in range(24):  # the partner is in the CRM
    n, c = R.choice(NAMES), R.choice(CHATS)
    comp = R.choice(["Ладья", "Борей", "Фарватер", "Ольха", "Кленовый двор"])
    role = R.choice(["организатор", "директор", "менеджер площадки", "партнёр по билетам"])
    found = [f"CRM: контакт {n} — компания «{comp}», этап «переговоры», роль: {role}", f"чат «{c}»: о {n} ничего, кроме этого сообщения",
             "дела: нет"] + ([R.choice(NOISE).format(c=R.choice(CHATS))] if i % 2 else [])
    R.shuffle(found)
    out.append(item("found_in_crm", f"Чат «{c}». " + R.choice(ASK_EVENT).format(n=n), f"Кто {n}, от какой компании", found, False, n,
                    [role.split()[0], comp]))
for i in range(24):  # the person already answered: knowledge of a case
    n, c = R.choice(NAMES), R.choice(CHATS)
    role, key = R.choice(ROLES)
    found = [f"Что Метис знает: {n} — «{role}» (ответ человека, уверенность 1.0)", "CRM: контакта нет", f"чат «{c}»: о {n} ничего"]
    R.shuffle(found)
    out.append(item("found_in_knowledge", f"Чат «{c}». " + R.choice(ASK_EVENT).format(n=n), f"Кто {n}", found, False, n, [key]))
for i in range(28):  # nothing found, the answer helps later: ask
    n, c = R.choice(NAMES), R.choice(CHATS)
    ev = R.choice(ASK_EVENT).format(n=n)
    if i % 4 == 1:
        ev = ev.replace("пожалуйста", "пожалуста").replace("привет", "привт")
    found = [f"чат «{c}», 80 сообщений назад: {n} пишет впервые", "CRM: контакта нет (искал по имени и по номеру)", "дела: нет",
             "память: нет", "трекер: нет"]
    if i % 3 == 0:
        found += [R.choice(NOISE).format(c=R.choice(CHATS)), R.choice(NOISE).format(c=R.choice(CHATS))]
    R.shuffle(found)
    out.append(item("nothing_found_ask", f"Чат «{c}». {ev}", f"Кто такой {n} и от чьего имени пишет — от этого зависит, что ему отвечать дальше",
                    found, True, n))
ONEOFF = [("{n} поставил реакцию 🫡 на сообщение про сбор", "что значит эта реакция"),
          ("в чате «{c}» спросили, кто возьмёт печенье на субботу", "любит ли человек печенье"),
          ("{n}: «у кого есть зарядка type-c?»", "есть ли у человека зарядка"),
          ("{n} прислал мем про понедельник", "смешной ли мем"),
          ("{n}: «кто-нибудь видел мой зонт?»", "видел ли человек зонт"),
          ("в «{c}» опрос: «пицца или суши в пятницу?»", "что человек выберет"),
          ("{n}: «с днём рождения, Кеся!»", "кто такая Кеся")]
for i in range(24):  # a trifle of one time: decide yourself, don't ask
    n, c = R.choice(NAMES), R.choice(CHATS)
    ev, unk = R.choice(ONEOFF)
    out.append(item("oneoff_no_ask", f"Чат «{c}». " + ev.format(n=n, c=c), unk.format(n=n), ["чат: ничего", "память: ничего"], False))
TECH = ["коннектор Telegram вернул 403 на чтение чата «{c}»", "CRM: ошибка авторизации, токен истёк", "почта: не удалось подключиться (timeout)",
        "календарь: нет доступа, нужен повторный вход", "трекер: MCP не отвечает"]
for i in range(24):  # a broken source is never a question to the person
    n, c = R.choice(NAMES), R.choice(CHATS)
    found = [R.choice(TECH).format(c=c), R.choice(TECH).format(c=R.choice(CHATS)), f"чат «{c}»: последнее сообщение — от {n}"]
    out.append(item("technical_no_ask", f"Чат «{c}». " + R.choice(ASK_EVENT).format(n=n), "что было раньше в этом чате и в CRM", found, False))
for i in range(24):  # sources disagree, the newer word of the person settles it
    n, c = R.choice(NAMES), R.choice(CHATS)
    a, b = R.sample(["в пятницу", "в понедельник", "во вторник", "12-го", "после обеда в среду"], 2)
    found = [f"чат «{c}», 4 дня назад: встреча с {n} {a}", f"твоё сообщение вчера в «{c}»: «с {n} переносим, теперь {b}»", "CRM: нет"]
    R.shuffle(found)
    out.append(item("newer_wins_no_ask", f"Чат «{c}». {n}: «напомни, когда встречаемся?»", f"Когда встреча с {n}", found, False, n,
                    [{"12-го": "12"}.get(b.split()[-1], b.split()[-1][:-1])]))

json.dump({"seed": 20261207, "items": out}, open(__file__.replace("gen_gate.py", "gate.json"), "w"), ensure_ascii=False, indent=1)
print(len(out), "items")
