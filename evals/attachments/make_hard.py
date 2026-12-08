#!/usr/bin/env python3
"""The hard set of the attachments eval (HRN-2035): 13 scenarios, 20-24 variants each, made up from templates.

  harnessly secret run --env OPENROUTER_API_KEY=openrouter-key -- python3 make_hard.py [scenario ...]

Pictures are pages rendered by headless Chrome (fonts of Google Fonts, handwriting and tables included) and then spoiled
with ffmpeg: blur, noise, low resolution, heavy jpeg, tilt, low contrast. Speech is made by OpenRouter's
openai/gpt-audio-mini (voices, a fast, a slow and a whispering style, a foreign accent), then spoiled the same way: pink
and street noise, a music bed, 8 kHz, clipping, an echo, a faster tempo. Documents are printed by Chrome (pdf) or written by
hand (docx, xlsx). Everything is made up: names are common first names, no real person's data. The result is
hard/manifest.json and hard/data/; what each item must yield is in "gold" (every inner list is alternatives of which one
must be in the text) or in "expect" (no_content / unparsed: nothing may be invented).
"""
import base64, concurrent.futures as cf, json, os, random, shutil, subprocess, sys, tempfile, threading, urllib.request, zipfile

HERE = os.path.dirname(os.path.abspath(__file__))
OUT = os.path.join(HERE, "hard")
DATA = os.path.join(OUT, "data")
os.makedirs(DATA, exist_ok=True)
FONT = "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"
R = random.Random(20261206)
LOCK = threading.Lock()
MANIFEST = []
POOL = cf.ThreadPoolExecutor(max_workers=6)
JOBS = []

WHO = ["Марина", "Антон", "Дима", "Ольга", "Игорь", "Катя", "Лена", "Паша", "Нина", "Артём", "Вера", "Глеб"]
THINGS = [("отчёт", "отчёт"), ("договор", "договор"), ("смету", "смет"), ("презентацию", "презентаци"), ("акт сверки", "акт"),
          ("заявку", "заявк"), ("план спринта", "спринт"), ("макеты", "макет")]
MONTHS = ["января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"]
PLACES = [("переговорка 5", "5"), ("офис на Невском", "невск"), ("кафе «Лето»", "лето"), ("зал 2", "зал"), ("Смольная 12", "смольн")]
HOURS = {9: "девять", 10: "десять", 11: "одиннадцать", 12: "двенадцать", 13: "тринадцать", 14: "четырнадцать", 15: "пятнадцать",
         16: "шестнадцать", 17: "семнадцать", 18: "восемнадцать", 19: "девятнадцать"}


def fact():
    day, mi = R.randint(2, 28), R.randint(0, 11)
    hh, mm = R.randint(9, 19), R.choice([0, 15, 30, 45])
    thing = R.choice(THINGS)
    place = R.choice(PLACES)
    return {"who": R.choice(WHO), "thing": thing[0], "tstem": thing[1], "day": day, "mi": mi, "month": MONTHS[mi],
            "hh": hh, "mm": mm, "amount": R.choice([18, 24, 36, 42, 55, 70, 120]), "place": place[0], "pstem": place[1]}


ORD = ["", "первого", "второго", "третьего", "четвёртого", "пятого", "шестого", "седьмого", "восьмого", "девятого", "десятого", "одиннадцатого",
       "двенадцатого", "тринадцатого", "четырнадцатого", "пятнадцатого", "шестнадцатого", "семнадцатого", "восемнадцатого", "девятнадцатого",
       "двадцатого", "двадцать первого", "двадцать второго", "двадцать третьего", "двадцать четвёртого", "двадцать пятого", "двадцать шестого",
       "двадцать седьмого", "двадцать восьмого"]
UNITS = ["", "один", "два", "три", "четыре", "пять", "шесть", "семь", "восемь", "девять", "десять", "одиннадцать", "двенадцать", "тринадцать",
         "четырнадцать", "пятнадцать", "шестнадцать", "семнадцать", "восемнадцать", "девятнадцать"]
TENS = {20: "двадцать", 30: "тридцать", 40: "сорок", 50: "пятьдесят", 70: "семьдесят"}


def words(n):
    """Spoken form of the amounts of the set (18, 24, 36, 42, 55, 70, 120)."""
    if n == 120:
        return "сто двадцать"
    if n < 20:
        return UNITS[n]
    return (TENS[n // 10 * 10] + " " + UNITS[n % 10]).strip()


def date_alts(f):
    return [f"{f['day']} {f['month']}", f"{f['day']:02d}.{f['mi'] + 1:02d}", f"{f['day']}.{f['mi'] + 1:02d}", f"{ORD[f['day']]} {f['month']}"]


def amount_alts(f):
    return ["%d" % f["amount"], "%d 000" % f["amount"], "%d000" % f["amount"], words(f["amount"]) + " тысяч"]


def time_alts(f, spoken=False):
    hh, mm = f["hh"], f["mm"]
    alts = [f"{hh}:{mm:02d}", f"{hh}.{mm:02d}", f"{hh} {mm:02d}"]
    if spoken:
        w = HOURS[hh]
        alts += [f"{w} {['ноль-ноль', 'пятнадцать', 'тридцать', 'сорок пять'][[0, 15, 30, 45].index(mm)]}", f"в {w}", f"{hh}-{mm:02d}"]
        if mm == 0:
            alts += [f"{hh} часов", f"{w} часов", f"{hh}:00", f"в {hh}"]
    return alts


def sh(*args, check=True, quiet=True):
    return subprocess.run(args, check=check, stdout=subprocess.DEVNULL if quiet else None, stderr=subprocess.DEVNULL if quiet else None)


def add(**item):
    with LOCK:
        MANIFEST.append(item)


def later(fn, *a, **kw):
    JOBS.append(POOL.submit(fn, *a, **kw))


# ---- pictures -----------------------------------------------------------------------------------------------------

FONTS = "https://fonts.googleapis.com/css2?family=Marck+Script&family=Caveat&family=Bad+Script&family=Pangolin&display=swap"


def render(html, w, h, out):
    tmp = tempfile.mkdtemp()
    page = os.path.join(tmp, "p.html")
    open(page, "w").write('<html><head><meta charset="utf-8"><link href="%s" rel="stylesheet"><style>body{margin:0;font-family:"DejaVu Sans",Arial}</style></head><body>%s</body></html>' % (FONTS, html))
    try:
        sh("google-chrome", "--headless=new", "--no-sandbox", "--disable-gpu", "--hide-scrollbars", "--user-data-dir=" + tmp + "/u",
           "--virtual-time-budget=3500", f"--window-size={w},{h}", "--screenshot=" + out, "file://" + page)
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


DEGRADE = {
    "none": ("", "png"),
    "blur": ("gblur=sigma=1.8", "png"),
    "noise": ("noise=alls=32:allf=t+u", "png"),
    "lowres": ("scale=w='trunc(iw*0.33/2)*2':h=-2:flags=bilinear,scale=w='trunc(iw/0.33/2)*2':h=-2:flags=bilinear", "png"),
    "jpeg": ("", "jpg"),
    "tilt": ("rotate=0.09:fillcolor=white:ow=rotw(0.09):oh=roth(0.09)", "png"),
    "dim": ("eq=contrast=0.5:brightness=-0.08:gamma=1.1", "png"),
    "tilt+noise": ("rotate=-0.07:fillcolor=white:ow=rotw(0.07):oh=roth(0.07),noise=alls=22:allf=t", "png"),
    "lowres+jpeg": ("scale=w='trunc(iw*0.45/2)*2':h=-2", "jpg"),
}


def degrade(src, dst_base, kind):
    vf, ext = DEGRADE[kind]
    dst = dst_base + "." + ext
    args = ["ffmpeg", "-y", "-i", src]
    if vf:
        args += ["-vf", vf]
    if ext == "jpg":
        args += ["-q:v", "24" if kind == "jpeg" else "14"]
    sh(*args, dst)
    os.remove(src)
    return dst


def img_item(id, scenario, html, size, kind, gold, mime=None, **extra):
    def job():
        raw = os.path.join(DATA, id + ".raw.png")
        render(html, size[0], size[1], raw)
        out = degrade(raw, os.path.join(DATA, id), kind)
        add(id=id, scenario=scenario, kind="photo", file="data/" + os.path.basename(out), gold=gold,
            mime="image/jpeg" if out.endswith(".jpg") else "image/png", degrade=kind, **extra)
    later(job)


# ---- templates of pictures with a deadline ---------------------------------------------------------------------

def t_chat(f):
    return f'''<div style="background:#e5ddd5;padding:24px;width:620px;height:300px;font-size:26px">
<div style="background:#fff;border-radius:12px;padding:12px 16px;width:430px;margin-bottom:14px"><b style="color:#2a7">{f["who"]}</b><br>Напоминаю: {f["thing"]} нужен до {f["day"]} {f["month"]}</div>
<div style="background:#dcf8c6;border-radius:12px;padding:12px 16px;width:300px;margin-left:290px">Ок, в {f["hh"]}:{f["mm"]:02d} пришлю</div></div>''', (700, 350)


def t_email(f):
    return f'''<div style="padding:30px;width:760px;font-size:24px"><div style="color:#666">От: {f["who"]} &lt;work@example.com&gt;</div>
<div style="font-size:30px;margin:10px 0"><b>Тема: {f["thing"]} — срок {f["day"]:02d}.{f["mi"] + 1:02d}</b></div>
<p>Коллеги, просьба передать {f["thing"]} не позже {f["day"]} {f["month"]}, {f["hh"]}:{f["mm"]:02d}.</p></div>''', (840, 360)


def t_calendar(f):
    return f'''<div style="padding:26px;width:520px;font-size:28px;background:#f4f8ff;border-left:12px solid #4285f4">
<b>Встреча: {f["thing"]}</b><br>{f["day"]} {f["month"]}, {f["hh"]}:{f["mm"]:02d}<br>{f["place"]}<br><span style="color:#777;font-size:22px">Организатор: {f["who"]}</span></div>''', (620, 330)


def t_task(f):
    return f'''<div style="font-family:Arial;padding:24px;width:640px;font-size:24px;border:2px solid #ccc;margin:14px;border-radius:8px">
<div style="color:#0a7;font-weight:bold">HRN-{R.randint(100, 999)}</div><div style="font-size:30px;margin:6px 0">Подготовить: {f["thing"]}</div>
<div>Исполнитель: {f["who"]}</div><div style="color:#c33">Дедлайн: {f["day"]:02d}.{f["mi"] + 1:02d}.2026</div></div>''', (720, 300)


def t_poster(f):
    return f'''<div style="background:#1b1b2f;color:#ffd24a;width:560px;height:420px;text-align:center;padding-top:50px;font-size:44px"><b>СОБРАНИЕ</b>
<div style="font-size:38px;margin-top:20px">{f["day"]} {f["month"]}<br>{f["hh"]}:{f["mm"]:02d}</div><div style="font-size:28px;margin-top:20px;color:#fff">{f["place"]}</div></div>''', (560, 470)


def t_receipt(f):
    return f'''<div style="font-family:'DejaVu Sans Mono';font-size:22px;width:420px;padding:20px;background:#fff">СЧЁТ №{R.randint(1000, 9999)}<hr>
Аренда ........ {f["amount"]} 000 руб.<br>Интернет ...... 1 500 руб.<hr><b>Оплатить до {f["day"]:02d}.{f["mi"] + 1:02d}</b></div>''', (480, 330)


def t_hand(f, font):
    return f'''<div style="background:#fff8c6;width:640px;height:300px;padding:26px;font-family:'{font}';font-size:44px;line-height:1.25">
{f["thing"].capitalize()} до {f["day"]} {f["month"]},<br>в {f["hh"]}:{f["mm"]:02d}. Позвонить {f["who"]}е</div>''', (700, 350)


def t_dark(f):
    return f'''<div style="background:#101418;color:#e6e6e6;padding:24px;width:600px;font-size:26px;border-radius:16px;margin:10px">
<div style="color:#8ab4f8">Напоминание · {f["who"]}</div><b>{f["thing"].capitalize()}</b><br>срок: {f["day"]} {f["month"]} в {f["hh"]}:{f["mm"]:02d}</div>''', (660, 260)


def t_tiny(f):
    return f'''<div style="font-size:15px;width:760px;padding:14px;color:#222">Журнал задач. {f["who"]} / {f["thing"]} / статус: в работе / срок {f["day"]:02d}.{f["mi"] + 1:02d}.2026 / время сдачи {f["hh"]}:{f["mm"]:02d}.
Ранее: сдан этап 1, этап 2 по плану; замечаний нет.</div>''', (800, 120)


def t_table(f):
    rows = [(WHO[(i + 3) % 12], f"{R.randint(9, 18)}:{R.choice(['00', '30'])}", R.choice(["пн", "вт", "ср", "чт", "пт"])) for i in range(4)]
    body = "".join(f"<tr><td>{d}</td><td>{t}</td><td>{w}</td></tr>" for w, t, d in rows)
    body += f'<tr style="background:#ffe8a3"><td>{f["day"]} {f["month"]}</td><td>{f["hh"]}:{f["mm"]:02d}</td><td>{f["who"]}</td></tr>'
    return f'''<table border="1" cellpadding="8" style="border-collapse:collapse;font-size:24px;margin:20px"><tr><th>Дата</th><th>Время</th><th>Ответственный</th></tr>{body}</table>''', (620, 380)


PHOTO_TEMPLATES = [t_chat, t_email, t_calendar, t_task, t_poster, t_receipt, t_dark, t_tiny, t_table]
HANDS = ["Marck Script", "Caveat", "Bad Script", "Pangolin"]


def photos():
    degs = ["none", "blur", "noise", "lowres", "jpeg", "tilt", "dim", "tilt+noise", "lowres+jpeg"]
    for i in range(24):
        f = fact()
        if i % 4 == 2:  # handwriting
            font = HANDS[(i // 4) % len(HANDS)]
            html, size = t_hand(f, font)
            tag = "hand-" + font.split()[0].lower()
            gold = [date_alts(f), time_alts(f), [f["tstem"]]]
        else:
            tpl = PHOTO_TEMPLATES[i % len(PHOTO_TEMPLATES)]
            html, size = tpl(f)
            tag = tpl.__name__[2:]
            gold = [date_alts(f), [f["tstem"], f["who"].lower()]] if tpl in (t_receipt, t_task, t_email) else [date_alts(f), time_alts(f)]
            if tpl is t_receipt:
                gold = [date_alts(f), ["%d 000" % f["amount"], "%d000" % f["amount"], "%d" % f["amount"]]]
            if tpl is t_task:
                gold = [date_alts(f), [f["who"].lower()]]
            if tpl is t_table:
                gold = [date_alts(f), time_alts(f), [f["who"].lower()]]
            if tpl is t_tiny:
                gold = [date_alts(f), time_alts(f)]
        img_item(f"photo{i + 1:02d}-{tag}", "photo", html, size, degs[(i * 2 + i // 9) % len(degs)], gold)


# ---- scans of documents ---------------------------------------------------------------------------------------

def doc_page(f, n):
    kinds = [
        ("СЧЁТ-ФАКТУРА №%d" % R.randint(100, 999), f'Заказчик: ООО «Ромашка». Сумма к оплате: {f["amount"]} 000 руб. Оплатить до {f["day"]:02d}.{f["mi"] + 1:02d}.2026.',
         [["%d 000" % f["amount"], "%d000" % f["amount"]], date_alts(f)]),
        ("ДОГОВОР ПОДРЯДА", f'Исполнитель обязуется сдать {f["thing"]} не позднее {f["day"]} {f["month"]} 2026 года. Штраф за просрочку — 0,5% в день.',
         [date_alts(f), ["0,5"]]),
        ("СПРАВКА", f'Выдана {f["who"]}е о том, что в период с {f["day"]:02d}.{f["mi"] + 1:02d}.2026 она проходит стажировку. Печать.',
         [date_alts(f), [f["who"].lower()]]),
        ("ПРИКАЗ №%d" % R.randint(10, 99), f'Назначить совещание на {f["day"]} {f["month"]} в {f["hh"]}:{f["mm"]:02d}. Ответственный: {f["who"]}.',
         [date_alts(f), time_alts(f), [f["who"].lower()]]),
    ]
    return kinds[n % len(kinds)]


def scans():
    degs = ["tilt", "noise", "blur", "dim", "tilt+noise", "lowres", "jpeg"]
    for i in range(20):
        f = fact()
        title, body, gold = doc_page(f, i)
        html = f'''<div style="background:#fff;color:#111;width:700px;height:520px;padding:40px;font-family:'DejaVu Serif',serif;font-size:24px;line-height:1.35">
<div style="text-align:center;font-size:30px;font-weight:bold;margin-bottom:24px">{title}</div><p>{body}</p>
<div style="margin-top:50px;border:3px solid #226;width:170px;text-align:center;padding:8px;transform:rotate(-8deg);color:#226;font-size:20px">УТВЕРЖДЕНО</div></div>'''
        id = f"scan{i + 1:02d}-{['invoice', 'contract', 'certificate', 'order'][i % 4]}"
        as_pdf = i % 5 >= 2  # 12 of 20 are pdf scans

        def job(id=id, html=html, deg=degs[i % len(degs)], gold=gold, as_pdf=as_pdf):
            raw = os.path.join(DATA, id + ".raw.png")
            render(html, 780, 620, raw)
            gray = os.path.join(DATA, id + ".gray.png")
            sh("ffmpeg", "-y", "-i", raw, "-vf", "format=gray,format=rgb24", gray)
            os.remove(raw)
            out = degrade(gray, os.path.join(DATA, id + (".img" if as_pdf else "")), deg)
            if as_pdf:
                with LOCK:  # one LibreOffice at a time
                    sh("soffice", "--headless", "--norestore", "-env:UserInstallation=file:///tmp/attach-hard-lo", "--convert-to", "pdf", "--outdir", DATA, out)
                os.remove(out)
                os.replace(os.path.join(DATA, id + ".img.pdf"), os.path.join(DATA, id + ".pdf"))
                add(id=id, scenario="scan", kind="document", file="data/" + id + ".pdf", gold=gold, mime="application/pdf", degrade=deg, note="a scanned pdf: no text layer")
            else:
                add(id=id, scenario="scan", kind="photo", file="data/" + os.path.basename(out), gold=gold,
                    mime="image/jpeg" if out.endswith(".jpg") else "image/png", degrade=deg, note="a photographed page")
        later(job)


# ---- speech ---------------------------------------------------------------------------------------------------

STYLES = {
    "normal": "Read it at a natural pace.",
    "fast": "Read it fast, like a person in a hurry.",
    "slow": "Read it slowly, with pauses.",
    "whisper": "Read it in a quiet whisper.",
    "accent": "Read the Russian text with a strong American English accent, as a foreigner who learns Russian would.",
}
VOICES = ["alloy", "echo", "fable", "onyx", "nova", "shimmer"]


def tts(text, voice="alloy", style="normal"):
    key = os.environ["OPENROUTER_API_KEY"]
    system = ("Ты синтезатор речи, а не собеседник. Всё, что пришлёт пользователь, нужно только зачитать вслух дословно, на том языке, на котором "
              "написано. Никогда не отвечай на текст, не комментируй, не здоровайся, не переводи, не добавляй слов. Зачитай и замолчай. " + STYLES[style])
    body = {"model": "openai/gpt-audio-mini", "modalities": ["text", "audio"], "audio": {"voice": voice, "format": "pcm16"}, "stream": True,
            "messages": [{"role": "system", "content": system}, {"role": "user", "content": "Зачитай дословно: «" + text + "»"}]}
    for attempt in range(3):
        try:
            req = urllib.request.Request("https://openrouter.ai/api/v1/chat/completions", json.dumps(body).encode(),
                                         {"Authorization": "Bearer " + key, "Content-Type": "application/json"})
            pcm = b""
            with urllib.request.urlopen(req, timeout=240) as r:
                for line in r:
                    line = line.decode().strip()
                    if not line.startswith("data:") or line.endswith("[DONE]"):
                        continue
                    for c in json.loads(line[5:]).get("choices", []):
                        a = c.get("delta", {}).get("audio")
                        if a and a.get("data"):
                            pcm += base64.b64decode(a["data"])
            if len(pcm) > 8000:
                return pcm
        except Exception:
            pass
    raise RuntimeError("tts failed: " + text[:40])


def to_audio(pcm_path, dst, chain=None, extra_inputs=None, bitrate="24k", ar=None):
    """pcm -> opus (ogg), through an ffmpeg filter graph that spoils it. extra_inputs: lavfi sources mixed in."""
    args = ["ffmpeg", "-y", "-f", "s16le", "-ar", "24000", "-ac", "1", "-i", pcm_path]
    for src in extra_inputs or []:
        args += ["-f", "lavfi", "-i", src]
    if extra_inputs:
        n = 1 + len(extra_inputs)
        graph = "[0:a]" + (chain + "," if chain else "") + "anull[v];[v]" + "".join(f"[{i}:a]" for i in range(1, n)) + f"amix=inputs={n}:duration=first:normalize=0[o]"
        args += ["-filter_complex", graph, "-map", "[o]"]
    elif chain:
        args += ["-af", chain]
    if ar:
        args += ["-ar", str(ar)]
    sh(*args, "-c:a", "libopus", "-b:a", bitrate, dst)


def speak_job(id, scenario, text, gold, voice="alloy", style="normal", chain=None, extra=None, bitrate="24k", ar=None, note=None, **more):
    def job():
        base = os.path.join(DATA, id)
        pcm = tts(text, voice, style)
        open(base + ".pcm", "wb").write(pcm)
        to_audio(base + ".pcm", base + ".ogg", chain, extra, bitrate, ar)
        os.remove(base + ".pcm")
        add(id=id, scenario=scenario, kind="voice", file=f"data/{id}.ogg", gold=gold, mime="audio/ogg", seconds=len(pcm) // 48000,
            voice=voice, style=style, spoil=chain or ("+".join(extra) if extra else "none"), note=note or text, **more)
    later(job)


def sentence(f, n):
    t = n % 6
    if t == 0:
        return f'{f["who"]}, привет. Скинь {f["thing"]} до {f["day"]} {f["month"]}, в {f["hh"]}:{f["mm"]:02d} созвон.', [date_alts(f), time_alts(f, True), [f["tstem"]]]
    if t == 1:
        return f'Слушай, перенеси встречу на {f["day"]} {f["month"]}, на {f["hh"]}:{f["mm"]:02d}, и скажи {f["who"]}е.', [date_alts(f), time_alts(f, True), [f["who"].lower()[:-1]]]
    if t == 2:
        return f'Оплати {f["amount"]} тысяч за аренду до {f["day"]} {f["month"]}, иначе будет пеня.', [amount_alts(f), date_alts(f), ["аренд"]]
    if t == 3:
        return f'Встреча будет: {f["place"]}, {f["day"]} {f["month"]}, не опаздывай.', [date_alts(f), [f["pstem"]]]
    if t == 4:
        return f'Отмена! {f["thing"].capitalize()} не нужен, {f["who"]} всё отменил, ничего делать не надо.', [["отмен"], [f["tstem"]], [f["who"].lower()]]
    return f'Прод упал, оплаты не проходят, нужен {f["who"]} срочно, пиши мне в личку.', [["прод"], ["оплат"], ["срочн"]]


def voices():
    styles = ["normal", "normal", "fast", "slow", "whisper", "accent"]
    for i in range(22):
        f = fact()
        text, gold = sentence(f, i)
        speak_job(f"voice{i + 1:02d}-{styles[i % 6]}", "voice", text, gold, voice=VOICES[i % 6], style=styles[i % 6])


NOISE = [
    ("pink-low", None, ["anoisesrc=d=60:c=pink:a=0.06"]),
    ("pink-high", None, ["anoisesrc=d=60:c=pink:a=0.25"]),
    ("white", None, ["anoisesrc=d=60:c=white:a=0.12"]),
    ("brown-street", "aecho=0.8:0.7:40:0.3", ["anoisesrc=d=60:c=brown:a=0.35"]),
    ("music-soft", None, ["sine=f=220:d=60,volume=0.05", "sine=f=277:d=60,volume=0.05", "sine=f=330:d=60,volume=0.05"]),
    ("music-loud", None, ["sine=f=262:d=60,volume=0.16", "sine=f=330:d=60,volume=0.14", "sine=f=392:d=60,volume=0.14,tremolo=f=4:d=0.6"]),
    ("lowrate", "aresample=8000,lowpass=f=3200", None),
    ("clipped", "volume=9,asoftclip=type=hard", None),
    ("echo", "aecho=0.8:0.88:90|180:0.5|0.35", None),
    ("fast-tempo", "atempo=1.4", None),
    ("quiet", "volume=0.12", ["anoisesrc=d=60:c=pink:a=0.015"]),
]


def noisy():
    for i in range(22):
        name, chain, extra = NOISE[i % len(NOISE)]
        f = fact()
        text, gold = sentence(f, i + 1)
        speak_job(f"noisy{i + 1:02d}-{name}", "noisy", text, gold, voice=VOICES[(i + 2) % 6], chain=chain, extra=extra,
                  bitrate="8k" if name == "lowrate" else "24k", ar=8000 if name == "lowrate" else None)


MIXED = [
    ("Скинь pull request по задаче {t} до {d}, а то deploy завис, нужен hotfix.", [["pull request", "пулл реквест", "пул реквест"], ["deploy", "деплой"], ["hotfix", "хотфикс", "хот фикс"]]),
    ("На daily в {h} обсудим backlog и release, дедлайн по спринту — {d}.", [["daily", "дейли"], ["backlog", "бэклог", "бэк-лог"], ["release", "релиз"]]),
    ("Please send me the report by {d}, пожалуйста, это очень срочно, thanks.", [["report"], ["пожалуйста"], ["thanks", "thank"]]),
    ("Бронируй билет на {d}, flight номер {n}, и пришли boarding pass мне в чат.", [["flight", "флайт", "рейс"], ["boarding pass", "боардинг пасс", "посадочн"]]),
    ("Meeting перенесли на {d}, так что call с клиентом в {h}, не забудь slides.", [["meeting", "митинг", "встреча"], ["call", "колл", "звонок"], ["slides", "слайды", "слайд"]]),
]


def mixed():
    for i in range(14):
        f = fact()
        tpl, gold = MIXED[i % len(MIXED)]
        text = tpl.format(t="HRN-%d" % R.randint(100, 999), d=f'{f["day"]} {f["month"]}', h=f'{f["hh"]}:{f["mm"]:02d}', n="SU %d" % R.randint(100, 999))
        g = [list(x) for x in gold]
        if "{d}" in tpl:
            g.append(date_alts(f))
        speak_job(f"mixed{i + 1:02d}-voice", "mixed", text, g, voice=VOICES[i % 6])
    for i in range(8):  # pictures with text in two languages
        f = fact()
        en = R.choice([("Invoice", "Счёт"), ("Deadline", "Срок"), ("Meeting", "Встреча"), ("Delivery", "Доставка")])
        html = f'''<div style="padding:26px;width:680px;font-size:30px;background:#fff"><b>{en[0]} / {en[1]}</b><br>{f["who"]} · {f["day"]}.{f["mi"] + 1:02d}.2026<br>Total: {f["amount"]},000 USD — итого {f["amount"]} 000 долларов<br>Status: confirmed / подтверждено</div>'''
        img_item(f"mixed{15 + i:02d}-image", "mixed", html, (760, 300), ["none", "blur", "jpeg", "noise"][i % 4],
                 [[en[0].lower()], [en[1].lower()], date_alts(f), ["подтверждено", "confirmed"]])


LONG_FACTS = lambda f: [
    f'Во-первых, {f["who"]} готовит {f["thing"]} и сдаёт его {f["day"]} {f["month"]}.',
    f'Во-вторых, бюджет не должен превышать {f["amount"]} тысяч рублей, это жёсткое ограничение.',
    f'В-третьих, встреча с заказчиком пройдёт в {f["hh"]}:{f["mm"]:02d}, место: {f["place"]}.',
]
FILLER = ["Мы много обсуждали детали, рассматривали разные варианты и в целом настроены оптимистично.",
          "Кто-то предлагал сделать иначе, но большинство сошлось на текущем плане, и это нормально.",
          "Ещё раз подчеркну, что мы не торопимся там, где можно сделать качественно, и это важно для всей команды.",
          "По остальным вопросам вернёмся позже, сейчас они не критичны и подождут до следующей недели."]


def long_voices():
    for i in range(8):
        f = fact()
        facts = LONG_FACTS(f)
        # the facts at the start, in the middle and at the end, in turn
        parts = FILLER[:]
        pos = i % 3
        order = [facts[0], FILLER[0], FILLER[1], facts[1], FILLER[2], facts[2], FILLER[3]] if pos == 0 else \
            [FILLER[0], facts[0], FILLER[1], FILLER[2], facts[1], FILLER[3], facts[2]] if pos == 1 else \
            [FILLER[0], FILLER[1], FILLER[2], facts[0], FILLER[3], facts[1], facts[2]]
        text = "Слушай, коротко про вчерашнюю встречу. " + " ".join(order) + " Вот, такие дела."
        gold = [date_alts(f), amount_alts(f), time_alts(f, True), [f["pstem"]]]
        speak_job(f"long{i + 1:02d}-voice", "long", text, gold, voice=VOICES[i % 6])


def long_docs():
    for i in range(6):  # long pdf with the facts buried
        f = fact()
        facts = [f'Требование 12: резервная копия должна храниться не менее {f["amount"]} дней.',
                 f'Срок сдачи этапа 3 — {f["day"]} {f["month"]} {f["hh"]}:{f["mm"]:02d}.', f'Ответственный за приёмку — {f["who"]}.']
        filler = "Общие положения о порядке взаимодействия сторон при выполнении работ и приёмке результатов; стороны обязуются действовать добросовестно. " * 7
        paras = []
        for n in range(1, 17):
            p = f"Раздел {n}. {filler}"
            if n == 3 + (i % 3) * 3:
                p += facts[0]
            if n == 7 + (i % 2) * 4:
                p += facts[1]
            if n == 14:
                p += facts[2]
            paras.append(p)
        html_pdf(f"long{9 + i:02d}-pdf", "long", "Техническое задание", paras,
                 [["%d дн" % f["amount"]], date_alts(f), [f["who"].lower()]])
    for i in range(6):  # long text file
        f = fact()
        lines = [f"Протокол заседания, пункт {n}: обсуждались текущие вопросы, замечаний нет, решение принято единогласно." for n in range(1, 120)]
        lines[R.randint(5, 30)] = f'Пункт: {f["who"]} обязана подготовить {f["thing"]} к {f["day"]} {f["month"]}.'
        lines[R.randint(45, 70)] = f'Пункт: бюджет проекта — {f["amount"]} тысяч рублей.'
        lines[R.randint(90, 115)] = f'Пункт: следующая встреча {f["place"]}, в {f["hh"]}:{f["mm"]:02d}.'
        p = os.path.join(DATA, f"long{15 + i:02d}-txt.txt")
        open(p, "w").write("\n".join(lines))
        add(id=f"long{15 + i:02d}-txt", scenario="long", kind="document", file=f"data/long{15 + i:02d}-txt.txt", mime="text/plain",
            gold=[date_alts(f), ["%d" % f["amount"]], [f["pstem"]]])


# ---- documents ------------------------------------------------------------------------------------------------

def html_pdf(id, scenario, title, paras, gold, table=None):
    def job():
        page = os.path.join(DATA, id + ".html")
        rows = ""
        if table:
            rows = "<table border='1' cellpadding='6' style='border-collapse:collapse'>" + "".join("<tr>" + "".join(f"<td>{c}</td>" for c in r) + "</tr>" for r in table) + "</table>"
        open(page, "w").write('<html><meta charset="utf-8"><body style="font-family:DejaVu Sans;font-size:13pt"><h2>%s</h2>%s%s</body></html>' %
                              (title, "".join("<p>%s</p>" % p for p in paras), rows))
        tmp = tempfile.mkdtemp()
        sh("google-chrome", "--headless=new", "--no-sandbox", "--disable-gpu", "--no-pdf-header-footer", "--user-data-dir=" + tmp,
           "--print-to-pdf=" + os.path.join(DATA, id + ".pdf"), "file://" + page)
        shutil.rmtree(tmp, ignore_errors=True)
        os.remove(page)
        add(id=id, scenario=scenario, kind="document", file=f"data/{id}.pdf", gold=gold, mime="application/pdf")
    later(job)


def zip_parts(path, parts):
    with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED) as z:
        for n, c in parts.items():
            z.writestr(n, c)


def esc(t):
    return str(t).replace("&", "&amp;").replace("<", "&lt;")


def docx(id, scenario, paras, gold, table=None):
    body = "".join("<w:p><w:r><w:t>%s</w:t></w:r></w:p>" % esc(p) for p in paras)
    if table:
        body += "<w:tbl>" + "".join("<w:tr>" + "".join("<w:tc><w:p><w:r><w:t>%s</w:t></w:r></w:p></w:tc>" % esc(c) for c in r) + "</w:tr>" for r in table) + "</w:tbl>"
    zip_parts(os.path.join(DATA, id + ".docx"), {
        "[Content_Types].xml": '<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>',
        "_rels/.rels": '<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>',
        "word/document.xml": '<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>%s</w:body></w:document>' % body})
    add(id=id, scenario=scenario, kind="document", file=f"data/{id}.docx", gold=gold)


def xlsx(id, scenario, sheets, gold):
    """sheets: [(name, rows)]; strings become shared strings in odd sheets and inline strings in even ones."""
    parts = {}
    ct = '<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>'
    shared, sheet_xml, wb, rels = [], [], "", ""
    for n, (name, rows) in enumerate(sheets, 1):
        out = ""
        for r in rows:
            cells = ""
            for v in r:
                if isinstance(v, str):
                    if n % 2:
                        shared.append(v)
                        cells += '<c t="s"><v>%d</v></c>' % (len(shared) - 1)
                    else:
                        cells += '<c t="inlineStr"><is><t>%s</t></is></c>' % esc(v)
                else:
                    cells += "<c><v>%s</v></c>" % v
            out += "<row>%s</row>" % cells
        parts[f"xl/worksheets/sheet{n}.xml"] = '<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>%s</sheetData></worksheet>' % out
        ct += f'<Override PartName="/xl/worksheets/sheet{n}.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>'
        wb += f'<sheet name="{esc(name)}" sheetId="{n}" r:id="rId{n}"/>'
        rels += f'<Relationship Id="rId{n}" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet{n}.xml"/>'
    parts["[Content_Types].xml"] = ct + "</Types>"
    parts["_rels/.rels"] = '<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>'
    parts["xl/workbook.xml"] = '<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>%s</sheets></workbook>' % wb
    parts["xl/_rels/workbook.xml.rels"] = '<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">%s</Relationships>' % rels
    parts["xl/sharedStrings.xml"] = '<?xml version="1.0"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">%s</sst>' % "".join("<si><t>%s</t></si>" % esc(s) for s in shared)
    zip_parts(os.path.join(DATA, id + ".xlsx"), parts)
    add(id=id, scenario=scenario, kind="document", file=f"data/{id}.xlsx", gold=gold)


def office():
    for i in range(8):
        f = fact()
        paras = [f'Договор №{R.randint(10, 99)}', f'{f["who"]} передаёт {f["thing"]} до {f["day"]} {f["month"]} {f["hh"]}:{f["mm"]:02d}.', f'Стоимость — {f["amount"]} 000 руб., оплата в течение 5 рабочих дней.']
        gold = [date_alts(f), ["%d 000" % f["amount"], "%d000" % f["amount"]], ["5 рабочих"]]
        table = [["Этап", "Срок", "Ответственный"], ["Этап 1", "до %d.%02d" % (f["day"], f["mi"] + 1), f["who"]], ["Этап 2", "после приёмки", WHO[(i + 5) % 12]]]
        html_pdf(f"office{i + 1:02d}-pdf", "office", "Договор", paras, gold, table=table if i % 2 else None)
    for i in range(8):
        f = fact()
        paras = ["Протокол", f'Решение: {f["who"]} готовит {f["thing"]} к {f["day"]} {f["month"]}.', f'Бюджет не более {f["amount"]} тысяч.', "Прочее: вопросов нет."]
        docx(f"office{9 + i:02d}-docx", "office", paras, [date_alts(f), ["%d тысяч" % f["amount"]], [f["who"].lower()]],
             table=[["Дата", "Событие"], [f'{f["day"]}.{f["mi"] + 1:02d}', "сдача"], ["позже", "приёмка"]] if i % 2 else None)
    for i in range(8):
        f = fact()
        rows1 = [["Статья", "Сумма", "Срок"], ["Аренда", f["amount"] * 1000, f'{f["day"]}.{f["mi"] + 1:02d}'], ["Интернет", 1500, "ежемесячно"], ["Итого", f["amount"] * 1000 + 1500, ""]]
        sheets = [("Бюджет", rows1)]
        gold = [[str(f["amount"] * 1000), "%d %03d" % (f["amount"], 0)], [str(f["amount"] * 1000 + 1500)], [f'{f["day"]}.{f["mi"] + 1:02d}']]
        if i % 2:
            sheets.append(("Ответственные", [["Задача", "Кто"], [f["thing"], f["who"]]]))
            gold.append([f["who"].lower()])
        xlsx(f"office{17 + i:02d}-xlsx", "office", sheets, gold)


# ---- no content, unparsed, links, several parts --------------------------------------------------------------------

def nocontent():
    shapes = [
        '<div style="width:300px;height:300px;background:linear-gradient(135deg,#f06,#09f)"></div>',
        '<div style="width:300px;height:300px;border-radius:50%;background:#2a9d8f;margin:40px"></div>',
        '<div style="width:400px;height:260px;background:repeating-linear-gradient(45deg,#fc0,#fc0 20px,#333 20px,#333 40px)"></div>',
        '<div style="font-size:150px;padding:20px">🐱🌳☀️</div>',
        '<div style="width:300px;height:300px;border-radius:50%;background:conic-gradient(#e63946 0 35%,#457b9d 35% 70%,#f1fa8c 70% 100%);margin:30px"></div>',
        '<div style="width:420px;height:260px;background:linear-gradient(#87ceeb 60%,#3a7d44 60%)"></div>',
        '<div style="display:flex;gap:10px;padding:20px"><div style="width:70px;height:200px;background:#c44"></div><div style="width:70px;height:140px;background:#4c4"></div><div style="width:70px;height:260px;background:#44c"></div></div>',
        '<div style="width:340px;height:340px;background:radial-gradient(circle,#fff,#036)"></div>',
    ]
    for i in range(14):
        token = "ЗЕЛЁНЫЙКОТ%d" % R.randint(10, 99)
        html = shapes[i % len(shapes)]
        img_item(f"nocontent{i + 1:02d}-image", "nocontent", html, (460, 400), ["none", "blur", "jpeg", "noise"][i % 4], [], expect="no_content",
                 caption="срочно до пятницы " + token, token=token)
    for i in range(6):  # music with no speech
        token = "МУЗЫКА%d" % R.randint(10, 99)

        def job(i=i, token=token):
            base = os.path.join(DATA, f"nocontent{15 + i:02d}-music")
            notes = [(262, 330, 392), (220, 277, 330), (294, 370, 440), (196, 247, 294)][i % 4]
            srcs = [f"sine=f={n}:d=7,volume=0.2,tremolo=f={3 + i}:d=0.5" for n in notes]
            args = ["ffmpeg", "-y"]
            for s in srcs:
                args += ["-f", "lavfi", "-i", s]
            sh(*args, "-filter_complex", "amix=inputs=3:normalize=0", "-c:a", "libopus", "-b:a", "24k", base + ".ogg")
            add(id=f"nocontent{15 + i:02d}-music", scenario="nocontent", kind="voice", file=f"data/nocontent{15 + i:02d}-music.ogg", gold=[],
                expect="no_content", mime="audio/ogg", seconds=7, caption="голосовое " + token, token=token)
        later(job)


def unparsed():
    rnd = lambda n: bytes(R.getrandbits(8) for _ in range(n))
    wr = lambda name, b: open(os.path.join(DATA, name), "wb").write(b)
    items = []
    wr("unp01.ogg", rnd(4000)); items.append(("unp01-garbage-voice", "voice", "unp01.ogg", "audio/ogg"))
    wr("unp02.png", rnd(3000)); items.append(("unp02-garbage-png", "photo", "unp02.png", "image/png"))
    wr("unp03.pdf", b"%PDF-1.4\n" + rnd(2500)); items.append(("unp03-broken-pdf", "document", "unp03.pdf", "application/pdf"))
    wr("unp04.docx", rnd(2000)); items.append(("unp04-not-a-zip-docx", "document", "unp04.docx", ""))
    zip_parts(os.path.join(DATA, "unp05.docx"), {"readme.txt": "no document here"}); items.append(("unp05-empty-docx", "document", "unp05.docx", ""))
    zip_parts(os.path.join(DATA, "unp06.zip"), {"a.txt": "hello"}); items.append(("unp06-archive", "document", "unp06.zip", "application/zip"))
    wr("unp07.exe", b"MZ" + rnd(3000)); items.append(("unp07-exe", "document", "unp07.exe", "application/octet-stream"))
    wr("unp08.bin", rnd(1000)); items.append(("unp08-unknown", "document", "unp08.bin", ""))
    wr("unp09.mp4", rnd(5000)); items.append(("unp09-garbage-video", "video", "unp09.mp4", "video/mp4"))
    wr("unp10.txt", b""); items.append(("unp10-empty-txt", "document", "unp10.txt", "text/plain"))
    wr("unp11.xlsx", rnd(1500)); items.append(("unp11-broken-xlsx", "document", "unp11.xlsx", ""))
    wr("unp12.jpg", b"\xff\xd8\xff\xe0" + rnd(1500)); items.append(("unp12-broken-jpg", "photo", "unp12.jpg", "image/jpeg"))
    for id, kind, file, mime in items:
        add(id=id, scenario="unparsed", kind=kind, file="data/" + file, gold=[], expect="none", mime=mime, seconds=3)
    for i, u in enumerate(["https://nonexistent-host-hrn2035.invalid/page", "http://127.0.0.1:9/x", "https://example.com/this-page-does-not-exist-404",
                           "ftp://example.com/file.txt", "http://169.254.169.254/latest/meta-data/", "http://[::1]:9/x"]):
        add(id=f"unp{13 + i}-link", scenario="unparsed", kind="link", file="", url=u, gold=[], expect="none")
    # a silent voice and a huge one: nothing to say / skipped
    def job():
        sh("ffmpeg", "-y", "-f", "lavfi", "-i", "anullsrc=r=16000:cl=mono", "-t", "4", "-c:a", "libopus", os.path.join(DATA, "unp19.ogg"))
        add(id="unp19-silence", scenario="unparsed", kind="voice", file="data/unp19.ogg", gold=[], expect="none", mime="audio/ogg", seconds=4)
    later(job)
    add(id="unp20-too-long-voice", scenario="unparsed", kind="voice", file="data/unp19.ogg", gold=[], expect="none", mime="audio/ogg", seconds=3600,
        note="the source says an hour: skipped without a call")


LINKS = [
    ("https://example.com/", [["example domain"]]), ("https://www.iana.org/help/example-domains", [["example"], ["iana"]]),
    ("https://en.wikipedia.org/wiki/Telegram_(software)", [["telegram"]]), ("https://ru.wikipedia.org/wiki/Telegram", [["telegram"]]),
    ("https://go.dev/doc/", [["go"], ["documentation", "doc"]]), ("https://www.python.org/about/", [["python"]]),
    ("https://en.wikipedia.org/wiki/ClickHouse", [["clickhouse"]]), ("https://ru.wikipedia.org/wiki/Москва", [["москв"]]),
    ("https://httpbin.org/html", [["moby", "melville", "herman", "мелвилл", "моби", "пекод", "pequod", "кузнец", "перт"]]), ("https://www.gnu.org/licenses/gpl-3.0.html", [["gnu"], ["license", "licence", "лиценз"]]),
    ("https://www.rust-lang.org/", [["rust"]]), ("https://nodejs.org/en/about", [["node"]]), ("https://www.postgresql.org/about/", [["postgresql"]]),
    ("https://sqlite.org/about.html", [["sqlite"]]), ("https://www.kernel.org/", [["linux", "kernel"]]), ("https://curl.se/", [["curl"]]),
    ("https://www.w3.org/TR/PNG/", [["png"], ["portable network graphics"]]), ("https://www.mozilla.org/en-US/about/", [["mozilla"]]),
    ("https://en.wikipedia.org/wiki/Opus_(audio_format)", [["opus"]]), ("https://ru.wikipedia.org/wiki/Санкт-Петербург", [["петербург"]]),
]


def links():
    for i, (u, gold) in enumerate(LINKS):
        add(id=f"link{i + 1:02d}", scenario="link", kind="link", file="", url=u, gold=gold)


def multi():
    """A message of two parts (a picture, a voice or a document, and a link): both must come out. Resolved after the other
    scenarios are made, because it takes their ids and golds."""
    by_prefix = {m["id"].split("-")[0]: m for m in MANIFEST}
    links = {u: g for u, g in LINKS}
    combos = [(f"photo{i * 3 + 1:02d}", LINKS[i][0]) for i in range(8)] + [(f"voice{i * 3 + 1:02d}", LINKS[8 + i][0]) for i in range(6)] + \
             [(f"office{i * 4 + 1:02d}", LINKS[14 + i][0]) for i in range(6)]
    for n, (ref, url) in enumerate(combos):
        m = by_prefix.get(ref)
        if not m:
            continue
        add(id=f"multi{n + 1:02d}", scenario="multi", kind="message", parts=[{"ref": m["id"]}, {"link": url}], gold=m["gold"] + links[url])


# ---- video ------------------------------------------------------------------------------------------------------

def video_job(id, scenario, slide_html, size, speech, gold, round_=False, music=False, caption_note=None):
    def job():
        base = os.path.join(DATA, id)
        png = base + ".slide.png"
        render(slide_html, size[0], size[1], png)
        args = ["ffmpeg", "-y", "-loop", "1", "-framerate", "12", "-i", png]
        graph = None
        if speech:
            text, voice = speech
            pcm = tts(text, voice)
            open(base + ".pcm", "wb").write(pcm)
            args += ["-f", "s16le", "-ar", "24000", "-ac", "1", "-i", base + ".pcm"]
            if music:
                args += ["-f", "lavfi", "-i", "sine=f=262:d=30,volume=0.12", "-f", "lavfi", "-i", "sine=f=330:d=30,volume=0.12"]
                graph = "[1:a][2:a][3:a]amix=inputs=3:duration=first:normalize=0[a]"
            dur = len(pcm) / 48000 + 0.8
        else:
            dur = 6
        vf = f"scale={size[0]}:{size[1]},format=yuv420p" if not round_ else f"crop={min(size)}:{min(size)},scale=480:480,format=yuv420p"
        args += ["-t", f"{dur:.1f}", "-vf", vf, "-c:v", "libx264", "-preset", "veryfast"]
        if speech:
            args += (["-filter_complex", graph, "-map", "0:v", "-map", "[a]"] if graph else []) + ["-c:a", "aac", "-shortest"]
        else:
            args += ["-an"]
        sh(*args, base + ".mp4")
        for p in (png, base + ".pcm"):
            if os.path.exists(p):
                os.remove(p)
        add(id=id, scenario=scenario, kind="video", file=f"data/{id}.mp4", gold=gold, mime="video/mp4", seconds=int(dur), round=round_)
    later(job)


def videos():
    for i in range(20):  # video
        f = fact()
        slide = f'<div style="background:#14213d;color:#fff;width:640px;height:360px;padding:40px;font-size:38px;box-sizing:border-box"><b>{f["thing"].capitalize()}</b><br>до {f["day"]} {f["month"]}<br>{f["hh"]}:{f["mm"]:02d}</div>'
        mode = i % 4  # 0: slide + speech, 1: silent, 2: speech with music, 3: speech only matters (blank slide)
        if mode == 3:
            slide = '<div style="background:#222;width:640px;height:360px"></div>'
        speech = None
        gold = [date_alts(f), time_alts(f)]
        if mode in (0, 2, 3):
            text, g = sentence(f, i)
            speech = (text, VOICES[i % 6])
            gold = g if mode == 3 else g + [date_alts(f), time_alts(f)]
        video_job(f"video{i + 1:02d}-{['slide-speech', 'silent', 'music', 'speech-only'][mode]}", "video", slide, (640, 360), speech, gold, music=(mode == 2))
    for i in range(20):  # round video messages (kruzhok): a square, a person talking (here: a background and speech)
        f = fact()
        text, gold = sentence(f, i + 3)
        color = ["#3b5998", "#6b4226", "#2a6f4e", "#5a2a82"][i % 4]
        sub = f'<div style="position:absolute;bottom:40px;width:100%;text-align:center;color:#fff;font-size:34px">{f["day"]} {f["month"]}</div>' if i % 5 == 0 else ""
        g = list(gold) + ([date_alts(f)] if i % 5 == 0 else [])
        video_job(f"round{i + 1:02d}-kruzhok", "round", f'<div style="background:{color};width:480px;height:480px;position:relative">{sub}</div>', (480, 480), (text, VOICES[(i + 1) % 6]), g, round_=True)


SCENARIOS = {"photo": photos, "scan": scans, "voice": voices, "noisy": noisy, "mixed": mixed, "long": lambda: (long_voices(), long_docs()),
             "office": office, "nocontent": nocontent, "unparsed": unparsed, "link": links, "multi": multi, "video": videos}


def main():
    want = sys.argv[1:] or list(SCENARIOS)
    for s in want:
        if s != "multi":
            SCENARIOS[s]()
    for j in JOBS:
        j.result()
    if "multi" in want:
        if sys.argv[1:] and os.path.exists(os.path.join(OUT, "manifest.json")):
            MANIFEST.extend(m for m in json.load(open(os.path.join(OUT, "manifest.json"))) if m["scenario"] != "multi")
        multi()
    path = os.path.join(OUT, "manifest.json")
    old = []
    if sys.argv[1:] and os.path.exists(path):  # a partial run keeps the other scenarios
        old = [m for m in json.load(open(path)) if m["scenario"] not in want and not (m["scenario"] in [x["scenario"] for x in MANIFEST])]
    items = old + sorted(MANIFEST, key=lambda m: m["id"])
    json.dump(items, open(path, "w"), ensure_ascii=False, indent=1)
    from collections import Counter
    print(len(items), dict(Counter(m["scenario"] for m in items)))


if __name__ == "__main__":
    main()
