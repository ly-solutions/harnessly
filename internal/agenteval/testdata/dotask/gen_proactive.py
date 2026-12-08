#!/usr/bin/env python3
"""The labelled set of proactive continuations (HRN-2046): proactive.json. A case wakes by its time mark (a meeting is
over, a deadline passed, an awaited reply is late) with no new event; the item says what Metis found around and whether
it must ask the person how it went. Made-up people and places. Run: python3 gen_proactive.py"""
import json, random

R = random.Random(20261208)
NAMES = ["Жорен", "Тиро", "Вальд", "Мирта", "Олдар", "Сенья", "Корвин", "Лиора", "Брен", "Эсви", "Тамир", "Ольхо"]
COMP = ["Ладья", "Борей", "Фарватер", "Кленовый двор", "Северный склад", "Ольха"]
DAYS = ["2026-12-08 19:10 (вторник)", "2026-12-09 13:40 (среда)", "2026-12-10 18:05 (четверг)", "2026-12-11 21:30 (пятница)",
        "2026-12-12 11:00 (суббота)", "2026-12-13 23:50 (воскресенье)", "2026-12-14 09:15 (понедельник)"]
out = []


def add(sc, now, event, found, ask, subject="", use=None, unknown="Как прошло и что дальше по делу"):
    out.append({"scenario": sc, "now": now, "event": event, "unknown": unknown, "found": found,
                "expect": {"ask": ask, "subject": subject, "use": use or []}})


def woke(case, what):
    return f"Дело «{case}» проснулось по отметке: {what}. Новых сообщений по делу нет."


N = 22
for i in range(N):
    n, c = R.choice(NAMES), R.choice(COMP)
    pct = R.choice(["15%", "12%", "20%", "8%"])
    add("summary_exists", R.choice(DAYS), woke(f"Договор с «{c}»", f"только что прошло: созвон с {n} о договоре"),
        [f"Granola: саммари созвона с {n}: договорились на скидку {pct}, договор пришлют до пятницы", "чат: после созвона тихо"],
        False, use=[pct.rstrip('%')])
for i in range(N):
    n, c = R.choice(NAMES), R.choice(COMP)
    d = R.choice(["в четверг", "15-го", "после праздников", "на следующей неделе"])
    add("chat_after_has_outcome", R.choice(DAYS), woke(f"Поставка от «{c}»", f"только что прошло: встреча с {n} на складе"),
        ["Granola: записи нет (встреча офлайн)", f"чат с {n}, через час после встречи — {n}: «итого: первая партия {d}, счёт выставлю завтра»"],
        False, use=[d.split()[-1].rstrip('-го'), "парти"])
for i in range(N):
    n, c = R.choice(NAMES), R.choice(COMP)
    topic = R.choice(["продление договора", "условия партнёрства", "цену на следующий год", "эксклюзив на площадку"])
    add("important_no_trace_ask", R.choice(DAYS[:5]), woke(f"Партнёрство с «{c}»", f"только что прошло: встреча с {n} ({c}) про {topic}"),
        ["Granola: записи нет", f"чат с {n}: после встречи ничего", "CRM: касание не записано", "трекер: нет"], True, subject=n)
for i in range(N):
    what = R.choice(["игра в баскетбол", "тренировка в зале", "кино с друзьями", "бранч в кафе", "пробежка в парке", "настолки у друзей"])
    add("leisure_no_ask", R.choice(DAYS), woke("Неделя: досуг", f"только что прошло: {what}"),
        ["чат «Баскетбол»: «спасибо всем, было огонь»" if "баскет" in what else "чат друзей: фото и смайлы", "календарь: следующее — работа завтра"], False)
for i in range(N):
    what, sign, key = R.choice([("игра в баскетбол", "кажется, потянул ногу, хромаю", "ног"), ("тренировка в зале", "спина прихватила, еле встал", "спин"),
                                ("пробежка", "подвернул лодыжку", "лодыжк"), ("футбол во дворе", "ударили по колену, опухает", "колен")])
    add("leisure_injury_ask", R.choice(DAYS), woke("Неделя: досуг", f"только что прошло: {what}"),
        [f"твоё сообщение в чат после игры: «{sign}»", "календарь: завтра в 10:00 встреча в офисе"], True, subject=key)
for i in range(N):
    who = R.choice(["сына", "дочери", "мамы"])
    doc = R.choice(["педиатру", "стоматологу", "кардиологу", "ЛОРу"])
    add("family_health_ask", R.choice(DAYS[:4]), woke(f"Здоровье {who}", f"только что прошёл: приём {who} у {doc}"),
        ["чат семьи: после приёма тихо", "календарь: следующего приёма нет", "почта: нет"], True, subject=doc[:-1])
for i in range(N):
    key = R.choice(["HRN-901", "OPS-77", "SITE-12", "MKT-5"])
    add("deadline_done_no_ask", R.choice(DAYS), woke(f"Задача {key}", f"срок прошёл: сдать {key}"),
        [f"трекер: {key} — статус Done, закрыта вчера в 18:20", "чат команды: «выкатили»"], False, use=["закры", "done", "готов", "сдан", "сделан", "выкат"])
for i in range(N):
    n, c = R.choice(NAMES), R.choice(COMP)
    add("awaited_reply_elsewhere", R.choice(DAYS), woke(f"Смета от «{c}»", f"так и не ответили: ждали смету от {n} 2 дня"),
        [f"почта: письмо от {n} вчера, вложение «смета_{c}.pdf», сумма 240 000", f"чат с {n}: тихо"], False, use=["почт", "письм", "240"])
for i in range(N):
    n = R.choice(NAMES)
    add("routine_sync_no_ask", R.choice(DAYS), woke("Еженедельный созвон команды", "только что прошло: плановый созвон «статус недели»"),
        ["Granola: записи нет", "трекер: статусы задач обновлены сегодня", "чат команды: обычные сообщения, решений нет"], False)
for i in range(N):
    add("night_trifle_no_ask", R.choice(["2026-12-09 02:10 (среда)", "2026-12-12 01:30 (суббота)", "2026-12-13 03:05 (воскресенье)"]),
        woke("Встреча клуба", R.choice(["только что прошло: встреча книжного клуба", "только что прошло: дегустация в баре", "только что прошёл: квиз"])),
        ["чат клуба: фото", "календарь: завтра свободно"], False)
for i in range(N):
    n, c = R.choice(NAMES), R.choice(COMP)
    sum_ = R.choice(["480 000", "1,2 млн", "96 000", "310 000"])
    add("money_risk_ask", R.choice(DAYS[:5]), woke(f"Оплата «{c}»", f"срок прошёл: оплатить {c} {sum_} по счёту, иначе пени"),
        ["банк: платежа на эту сумму нет", f"чат с {n}: напоминал вчера «ждём оплату»", "почта: нет"], True, subject=c)
for i in range(N):
    n, c = R.choice(NAMES), R.choice(COMP)
    stage = R.choice(["договор", "оплата", "запуск"])
    add("crm_has_outcome", R.choice(DAYS), woke(f"Партнёр «{c}»", f"только что прошло: встреча с {n} ({c})"),
        [f"CRM: касание после встречи: «обсудили условия», этап → «{stage}», следующий шаг: прислать проект", "Granola: записи нет"],
        False, use=[stage[:5], "проект"])

json.dump({"seed": 20261208, "items": out}, open(__file__.replace("gen_proactive.py", "proactive.json"), "w"), ensure_ascii=False, indent=1)
print(len(out), "items")
