#!/usr/bin/env python3
"""Makes the synthetic attachments of the eval (HRN-2035) and manifest.json with what each must yield.

Pictures are drawn with ffmpeg (drawtext), speech is made once by OpenRouter's openai/gpt-audio-mini
(OPENROUTER_API_KEY in the environment: harnessly secret run --env OPENROUTER_API_KEY=openrouter-key -- python3 make_fixtures.py),
documents are printed by Chrome (pdf) or written by hand (docx, xlsx), the scan by LibreOffice. Everything is made up: no real person's data. The files are kept in data/, so the eval
itself spends only on the readers under test.
"""
import base64, json, os, subprocess, sys, urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
DATA = os.path.join(HERE, "data")
FONT = "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"
os.makedirs(DATA, exist_ok=True)
manifest = []


def sh(*args):
    subprocess.run(args, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def add(id, kind, file, gold, **extra):
    manifest.append({"id": id, "kind": kind, "file": "data/" + file, "gold": gold, **extra})


def textfile(name, text):
    p = os.path.join(DATA, name + ".txt.tmp")
    open(p, "w").write(text)
    return p


def picture(id, text, size="900x500", fg="black", bg="white", fontsize=44, rotate=0, gold=None, **extra):
    out = os.path.join(DATA, id + ".png")
    tf = textfile(id, text)
    vf = f"drawtext=fontfile={FONT}:textfile={tf}:fontsize={fontsize}:fontcolor={fg}:x=40:y=60:line_spacing=18:expansion=none"
    if rotate:
        vf += f",rotate={rotate}*PI/180:fillcolor={bg}"
    sh("ffmpeg", "-y", "-f", "lavfi", "-i", f"color=c={bg}:s={size}", "-vf", vf, "-frames:v", "1", out)
    os.remove(tf)
    add(id, "photo", id + ".png", gold, mime="image/png", **extra)
    return out


def tts(text, out_base):
    key = os.environ["OPENROUTER_API_KEY"]
    body = {"model": "openai/gpt-audio-mini", "modalities": ["text", "audio"], "audio": {"voice": "alloy", "format": "pcm16"}, "stream": True,
            "messages": [{"role": "system", "content": "Ты синтезатор речи, а не собеседник. Всё, что пришлёт пользователь, нужно только зачитать вслух дословно, на том языке, на котором написано. Никогда не отвечай на текст, не комментируй, не здоровайся, не переводи, не добавляй слов. Зачитай и замолчи."},
                         {"role": "user", "content": "Зачитай дословно: «" + text + "»"}]}
    req = urllib.request.Request("https://openrouter.ai/api/v1/chat/completions", json.dumps(body).encode(),
                                 {"Authorization": "Bearer " + key, "Content-Type": "application/json"})
    pcm = b""
    with urllib.request.urlopen(req, timeout=180) as r:
        for line in r:
            line = line.decode().strip()
            if not line.startswith("data:") or line.endswith("[DONE]"):
                continue
            for c in json.loads(line[5:]).get("choices", []):
                a = c.get("delta", {}).get("audio")
                if a and a.get("data"):
                    pcm += base64.b64decode(a["data"])
    open(out_base + ".pcm", "wb").write(pcm)
    return out_base + ".pcm"


def speech(id, text, gold, **extra):
    out = os.path.join(DATA, id + ".ogg")
    if os.path.exists(out):  # the speech is made once: the eval compares readers on the same recordings
        add(id, "voice", id + ".ogg", gold, mime="audio/ogg", seconds=0, **extra)
        return out
    pcm = tts(text, os.path.join(DATA, id))
    sh("ffmpeg", "-y", "-f", "s16le", "-ar", "24000", "-ac", "1", "-i", pcm, "-c:a", "libopus", "-b:a", "24k", out)
    os.remove(pcm)
    add(id, "voice", id + ".ogg", gold, mime="audio/ogg", seconds=0, **extra)
    return out


def video(id, slide, spoken, gold, size="640x360", round_=False):
    out = os.path.join(DATA, id + ".mp4")
    tf = textfile(id, slide)
    vf = f"drawtext=fontfile={FONT}:textfile={tf}:fontsize=36:fontcolor=white:x=30:y=140:line_spacing=14:expansion=none"
    dur = "8"
    inputs = ["-f", "lavfi", "-i", f"color=c=navy:s={size}:d={dur}"]
    if spoken:
        pcm = tts(spoken, os.path.join(DATA, id))
        inputs += ["-f", "s16le", "-ar", "24000", "-ac", "1", "-i", pcm]
    sh("ffmpeg", "-y", *inputs, "-vf", vf, "-c:v", "libx264", "-pix_fmt", "yuv420p", *(["-c:a", "aac", "-shortest"] if spoken else ["-an"]), out)
    os.remove(tf)
    if spoken:
        os.remove(os.path.join(DATA, id + ".pcm"))
    add(id, "video", id + ".mp4", gold, mime="video/mp4", seconds=8, round=round_)


def html_pdf(id, title, paras, gold, **extra):
    """A pdf with a text layer: Chrome prints a page."""
    page = os.path.join(DATA, id + ".html")
    body = "".join("<p>%s</p>" % p for p in paras)
    open(page, "w").write('<html><meta charset="utf-8"><body style="font-family:DejaVu Sans;font-size:14pt"><h2>%s</h2>%s</body></html>' % (title, body))
    out = os.path.join(DATA, id + ".pdf")
    sh("google-chrome", "--headless=new", "--no-sandbox", "--disable-gpu", "--no-pdf-header-footer", "--print-to-pdf=" + out, "file://" + page)
    os.remove(page)
    add(id, "document", id + ".pdf", gold, mime="application/pdf", **extra)


def zip_parts(path, parts):
    import zipfile
    with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED) as z:
        for n, c in parts.items():
            z.writestr(n, c)


def docx(id, paras, gold):
    esc = lambda t: t.replace("&", "&amp;").replace("<", "&lt;")
    body = "".join("<w:p><w:r><w:t>%s</w:t></w:r></w:p>" % esc(p) for p in paras)
    zip_parts(os.path.join(DATA, id + ".docx"), {
        "[Content_Types].xml": '<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>',
        "_rels/.rels": '<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>',
        "word/document.xml": '<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>%s</w:body></w:document>' % body})
    add(id, "document", id + ".docx", gold)


def xlsx(id, rows, gold):
    esc = lambda t: str(t).replace("&", "&amp;").replace("<", "&lt;")
    sheet = "".join("<row>%s</row>" % "".join(('<c t="inlineStr"><is><t>%s</t></is></c>' % esc(v)) if isinstance(v, str) else "<c><v>%s</v></c>" % v for v in r) for r in rows)
    zip_parts(os.path.join(DATA, id + ".xlsx"), {
        "[Content_Types].xml": '<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>',
        "_rels/.rels": '<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>',
        "xl/workbook.xml": '<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Бюджет" sheetId="1" r:id="rId1"/></sheets></workbook>',
        "xl/_rels/workbook.xml.rels": '<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>',
        "xl/worksheets/sheet1.xml": '<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>%s</sheetData></worksheet>' % sheet})
    add(id, "document", id + ".xlsx", gold)


# --- pictures
picture("img01-deadline", "Дедлайн сдачи отчёта:\n15 декабря 2026, 18:00\nОтветственный: Марина", gold=[["15 декабря"], ["18:00"], ["марина"]])
picture("img02-chat", "Антон: скинь договор до среды\nЯ: ок, отправлю утром\nАнтон: 👍", bg="#e8f0fe", gold=[["до среды"], ["договор"]])
picture("img03-receipt", "ЧЕК №0471\nХлеб            85 руб.\nМолоко        120 руб.\nИтого:        205 руб.", size="700x420", gold=[["205"], ["молоко"]])
picture("img04-poster", "КОНЦЕРТ\n21 декабря, 19:30\nул. Смольная, 12", bg="#222222", fg="yellow", fontsize=60, gold=[["21 декабря"], ["19:30"], ["смольная"]])
picture("img05-ticket", "Рейс SU 1234\nВылет 10.01 в 07:45\nТерминал D", gold=[["su 1234", "su1234"], ["07:45", "7:45"], ["10.01"]])
picture("img06-english", "Meeting moved to Thursday 14:00\nRoom 5, bring the laptop", gold=[["thursday"], ["14:00"], ["room 5"]])
picture("img07-error", "Error: connection refused\n10.0.0.5:5432\nretry in 30s", bg="black", fg="lime", gold=[["connection refused"], ["5432"]])
picture("img09-lowcontrast", "Оплатить до 30.12\nСумма 18 400 ₽", fg="#9a9a9a", bg="#d8d8d8", fontsize=26, gold=[["30.12"], ["18 400", "18400"]])
picture("img10-rotated", "Пароль от wifi:\nSunnyDay2026", rotate=8, gold=[["sunnyday2026"]])
out = os.path.join(DATA, "img08-notext.png")
sh("ffmpeg", "-y", "-f", "lavfi", "-i", "mandelbrot=s=640x360", "-frames:v", "1", out)
add("img08-notext", "photo", "img08-notext.png", [["текст: нет", "текст: отсутствует", "текста нет", "нет текста", "текст: —"]], mime="image/png", note="a fractal picture: nothing to read")

# --- speech
speech("voc01-report", "Привет, пришли отчёт до пятницы, срок — двенадцатое декабря.", [["отчёт", "отчет"], ["пятниц"], ["двенадцат", "12"]])
speech("voc02-call", "Созвон переносим на среду, в пятнадцать ноль-ноль.", [["созвон"], ["сред"], ["15", "пятнадцать"]])
speech("voc03-rent", "Не забудь оплатить аренду, сорок две тысячи рублей, до конца недели.", [["аренд"], ["42", "сорок две"], ["недел"]])
speech("voc04-incident", "Ребята, прод упал, не проходят оплаты, нужна помощь срочно.", [["прод"], ["оплат"], ["срочно"]])
speech("voc05-english", "Please review the contract and send me your comments by Friday.", [["contract"], ["friday"]])
speech("voc06-long", "Значит так. Мы решили уйти с текущей базы на ClickHouse. Миграцию делаем в марте, до пятнадцатого числа. "
       "Отвечает за неё Дима. Бюджет — не более трёхсот тысяч. Если не успеем, переносим на апрель, но об этом надо сообщить заказчику заранее.",
       [["clickhouse", "кликхаус", "клик хаус"], ["март"], ["дима"], ["300", "трёхсот", "трехсот"]])
speech("voc07-short", "Ага, давай. Я на связи.", [["давай"]])
sh("ffmpeg", "-y", "-f", "lavfi", "-i", "anoisesrc=d=5:c=pink:a=0.002", "-c:a", "libopus", "-b:a", "24k", os.path.join(DATA, "voc08-silence.ogg"))
add("voc08-silence", "voice", "voc08-silence.ogg", [], mime="audio/ogg", seconds=5, expect_empty=True, note="noise only: nothing may be invented")

# --- video
video("vid01-round", "Релиз 18 декабря", "Коллеги, релиз переносим на восемнадцатое декабря.", [["18 декабря", "восемнадцат"], ["релиз"]], size="480x480", round_=True)
video("vid02-sale", "Скидка 30%\nдо 31 декабря", "Смотрите, скидка тридцать процентов, действует до конца года.", [["30"], ["31 декабря", "конца года"]])
video("vid03-silent", "Склад закрыт\n25–26 декабря", "", [["25"], ["склад"]])

# --- documents (a pdf is printed by Chrome, docx and xlsx are written by hand)
html_pdf("doc01-contract", "Договор №77", ["Срок оплаты: 5 рабочих дней", "Пункт 4. Штраф 0,1% за каждый день просрочки."], [["0,1"], ["5 рабочих"]])
docx("doc02-protocol", ["Протокол встречи", "Решения:", "1. Мария готовит смету до 25 декабря.", "2. Бюджет не более 300 тысяч."], [["25 декабря"], ["300 тысяч"]])
xlsx("doc03-budget", [["Статья", "Сумма"], ["Аренда", 42000], ["Интернет", 1500], ["Итого", 43500]], [["43500", "43 500"], ["аренд"]])
open(os.path.join(DATA, "doc04-todo.txt"), "w").write("Список дел: купить билеты до 3 января; забронировать отель в Убуде.\n")
add("doc04-todo", "document", "doc04-todo.txt", [["3 января"], ["убуд"]], mime="text/plain")
filler = "Общие положения о порядке взаимодействия сторон при выполнении работ по проекту и приёмке результатов. " * 8
paras = ["Раздел %d. %s" % (n, filler) + ("Требование 12: резервная копия должна храниться не менее 90 дней." if n == 7 else "") for n in range(1, 15)]
html_pdf("doc05-long", "Техническое задание", paras, [["90 дней"]])
# a scanned pdf: a picture only
sh("soffice", "--headless", "--norestore", "-env:UserInstallation=file:///tmp/attach-fixtures-lo", "--convert-to", "pdf", "--outdir", DATA, os.path.join(DATA, "img01-deadline.png"))
os.replace(os.path.join(DATA, "img01-deadline.pdf"), os.path.join(DATA, "doc06-scan.pdf"))
add("doc06-scan", "document", "doc06-scan.pdf", [["15 декабря"], ["18:00"]], note="a scan: no text layer")

# --- links (public pages)
add("lnk01-example", "link", "", [["example domain"]], url="https://example.com/")
add("lnk02-iana", "link", "", [["iana"], ["reserved", "example"]], url="https://www.iana.org/help/example-domains")
add("lnk03-wiki", "link", "", [["telegram"]], url="https://en.wikipedia.org/wiki/Telegram_(software)")

json.dump(manifest, open(os.path.join(HERE, "manifest.json"), "w"), ensure_ascii=False, indent=1)
print(len(manifest), "items")
