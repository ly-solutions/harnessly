# Видео: настоящая анимация

Всё в сцене висит на одном времени. Для 2D основной выбор — GSAP: хореография, типографика, рисование путей, морфинг, камера. Кит отдаёт сама
библиотека, без CDN, и в страницу попадает только то, что доска попросила.

## Как подключить

В `<head>` доски, после `support.js`:

```html
<script src="/__lib/motion/gsap.min.js"></script>
<script src="/__lib/motion/DrawSVGPlugin.min.js"></script>   <!-- только то, что нужно сцене -->
<script src="/__lib/motion/tk.js"></script>
<script>
tkVideo.motion(function (root) {
  tk.enter('.title', { at: 0.3, from: 'up' });
  tk.draw('.route path', { at: 0.9, dur: 1.4 });
  tk.tl.to('.dot', { x: '40vw', duration: 1.2, ease: 'power2.inOut' }, 1.0);
});
</script>
```

- `tkVideo.motion(fn)` вызывает fn один раз, когда доска нарисована, а шрифты и картинки загружены. Все твины внутри собираются вместе и
  перематываются временем сцены. Всё строй внутри fn, а не сверху скрипта: элементов ещё нет.
- Не запускай, не останавливай и не перематывай сам, не трогай `gsap.ticker`, `ScrollTrigger`, `onUpdate` с памятью и `Math.random` во время
  отрисовки. Случайные значения, выбранные один раз в fn, можно: рантайм задаёт зерно.
- В `/__lib/motion/` лежат: `gsap.min.js`, `tk.js`, `rig.js` и `art/` (герои, предметы, фоны: `{{cli}} design video guide characters`), `CustomEase`, `CustomBounce`, `CustomWiggle`, `EasePack`, `DrawSVGPlugin`, `MorphSVGPlugin`,
  `MotionPathPlugin`, `SplitText`, `Physics2DPlugin`, `PhysicsPropsPlugin`, `ScrambleTextPlugin`, `TextPlugin`, `Flip` (все `.min.js`).
- На одном элементе не смешивай `data-build-in`/`data-tk-at` и GSAP: оба пишут его прозрачность и трансформацию.
- Отмечай биты для таймлайна: `data-tk-mark="1.0"` (секунды) на `data-block` даёт человеку момент для комментария и ничего не двигает. Задай
  длину сцены: `{{cli}} design video scene set <id> "<сцена>" --dur 8s`. `tkVideo.info().motionDur` — где кончается твоя анимация; проверка
  предупредит, если она длиннее сцены.

## Целая сцена для начала

Сцена — один файл `.dc.html` в проекте, с именем своей страницы. Здесь она вся: head с китом и анимацией, шаблон в `<x-dc>` (стили в
`<helmet>`, потом `<main>`) и пустой компонент, который ждёт движок. Шесть секунд, оба формата, `design video check` на ней чистая.
Поставь `--dur 6s` и меняй мысль, а не скелет.

```html
<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Заказы растут</title>
<link rel="stylesheet" href="./deck-theme.css">
<script src="./support.js"></script>
<script src="/__lib/motion/gsap.min.js"></script>
<script src="/__lib/motion/tk.js"></script>
<script>
tkVideo.motion(function (root) {
  var count = root.querySelector('.count');
  var n = { v: 0 };
  tk.enter('.title', { at: 0.3, from: 'up' });
  tk.tl.fromTo('.bar', { scaleY: 0 }, { scaleY: 1, duration: 0.7, stagger: 0.12, ease: 'expo.out' }, 1.1);
  // Число тоже зависит только от времени: между кадрами ничего не помнится.
  tk.tl.fromTo(n, { v: 0 }, { v: 128, duration: 1.4, ease: 'power2.out',
    onUpdate: function () { count.textContent = Math.round(n.v); } }, 1.1);
  // Камера — одно движение обёртки. То, что стоит у края, при наезде уходит за кадр.
  tk.camera('.world', { at: 3.2, dur: 1.8, zoom: 1.05 });
});
</script>
</head>
<body>
<x-dc>
<helmet><style>
html,body{margin:0;background:var(--deck-bg)}
.slide{position:relative;width:100vw;height:100vh;container-type:size;overflow:hidden;background:var(--deck-bg);color:var(--deck-ink);font-family:var(--deck-font)}
.world{position:absolute;inset:0}
.title,.num{position:absolute;left:10cqw;margin:0;line-height:1.2}
.title{top:12cqh;font-size:7cqmin;font-weight:700}
.num{top:28cqh;font-size:14cqmin;font-weight:800;font-variant-numeric:tabular-nums;color:var(--deck-acc)}
.bars{position:absolute;left:10cqw;right:10cqw;bottom:14cqh;height:32cqh;display:flex;align-items:flex-end;gap:3cqw}
.bar{flex:1;transform-origin:50% 100%;border-radius:1cqmin;background:var(--deck-acc)}
@container (orientation: portrait) { .title{top:16cqh;font-size:8cqmin} .bars{bottom:24cqh;height:34cqh} }
</style></helmet>
<main class="board slide"><div class="world">
  <h1 class="title" data-block="Заголовок" data-tk-mark="0.3">Заказы растут</h1>
  <p class="num" data-block="Число" data-tk-mark="1.1">+<span class="count">0</span>%</p>
  <div class="bars" data-block="Столбцы">
    <i class="bar" style="height:35%"></i><i class="bar" style="height:50%"></i><i class="bar" style="height:72%"></i><i class="bar" style="height:100%"></i>
  </div>
</div></main>
</x-dc>
<script type="text/x-dc" data-dc-script>
class Component extends DCLogic { renderVals() { return {}; } }
</script>
</body>
</html>
```

## Пресеты

`tk.enter`, `tk.exit`, `tk.accent`, `tk.camera` (`.drift`, `.shake`), `tk.draw`, `tk.text`, `tk.physical.drop`, `tk.physical.hop` и живые: `tk.morph`,
`tk.drawHand`, `tk.squash`, `tk.inertia`, `tk.parallax`, `tk.particles`. Сцена с героем пишется как действия героя через `tk.rig`:
`{{cli}} design video guide characters`. Каждый принимает `at` в секундах,
добавляет в `tk.tl` и возвращает его. Параметры — в начале `/__lib/motion/tk.js`. Пресеты — для обычных движений, а то, что делает сцену её
собственной, пиши твинами на `tk.tl`: одни пресеты выглядят как пресеты.

## Правила, которые держат кадр честным

- **Никогда два твина на одно свойство одного элемента в одно время.** Поздний берёт начальное значение при первом проходе, и кадр, полученный
  перемоткой, отличается от того же кадра при проигрывании. Камеру двигай по одному твину за раз или раздели движения по обёрткам. Проверка
  называет это `motion-overlap`.
- **Начальные значения — через `fromTo` или `gsap.set` в начале,** движение — через `to`. Не ставь `from` после `to` на том же свойстве.
- **`DrawSVG` владеет `stroke-dasharray`.** Чтобы нарисовать пунктир, рисуй маску поверх него.
- **Анимируй `x`, `y`, `scale`, `rotation`, `opacity`.** `top`, `left`, `width`, `height` сдвигают раскладку и дрожат.
- **Размеры в `vw`, `vh`, `vmin`, `%` или `calc(var(--u) * n)`,** чтобы одна сцена служила 16:9 и 9:16.

## Ремесло

- **Одна движущаяся идея за раз.** На ключевой элемент одно главное движение. Глаз идёт за движением: решай, куда он смотрит в каждый момент.
- **Тайминг.** Вход 400–700 мс, акцент 200–300 мс, выход примерно вдвое короче входа, stagger 40–80 мс. Действия перекрываются: следующее
  начинается до конца предыдущего. Потом покой: после появления текста секунда на каждые 2–3 слова.
- **У easing есть характер.** Входы `expo.out`, `power3.out`; выходы `power2.in`; перемещения `power2.inOut`; живое `back.out(1.7)`,
  `elastic.out(1, 0.5)`, `CustomBounce`. `linear` только для постоянного дрейфа и вращения.
- **Принципы.** Предвосхищение перед большим движением, захлёст и перекрытие после него, сжатие и растяжение у того, что имеет вес, дуги вместо
  прямых (`MotionPathPlugin`), вторичное действие на медленном слое, параллакс на слоях глубины.
- **Камера делает сцену.** Положи сцену в одну обёртку `.world` и двигай её: наезд на главное, панорама вдоль пути. Медленный дрейф на 1–2%
  оживляет статичный кадр. Наезд выталкивает за кадр то, что стоит у края: проверка тогда предупреждает о блоке за кадром, и дело в
  камере, а не в месте блока. Если блок своё отработал, это нормально; иначе наезжай меньше или держи его ближе к середине.
- **Текст.** Раскрывай по словам или строкам через `SplitText` и маску, а не целыми блоками. Число считает вверх со `snap`.
- **Безопасные зоны.** Главное во внутренних 80%. В 9:16 не ставь в верхние 250 px и нижние 400 px из 1920.
- **Не надо:** появлять всё одинаково, подпрыгивать всем подряд, двигать несколько конкурирующих вещей, заканчивать пустым кадром, делать
  движение без смысла.

## Язык движения (уровень Apple / Linear / Stripe)

- **Анти-слоп в видео.** Запрещены: одинаковые `fade-in` на все блоки подряд, шаблонные карточки с тонкими рамками вокруг каждого тезиса,
  `linear` или дефолтный `ease` для входов, статичные «мёртвые» секунды без жизни камеры, перегруженные текстовые абзацы на экране.
- **Сценарные биты и перекрытие.** Строй каждую сцену из 3–4 чётких ритмических битов: вход главного смысла → визуальное доказательство
  (счётчик, прогресс, SVG-траектория, трансформация UI) → пауза на считывание → фиксация/пэкшот. Запускай следующий бит с перекрытием
  `-=0.2`..`-=0.35`, не жди полной остановки предыдущего.
- **Кинетическая типографика.** Заголовки раскрывай по строкам или словосочетаниям из клип-маски (`overflow: hidden`, `yPercent: 110 → 0`,
  `expo.out` / `power3.out`, `0.4–0.6 с`), не рассыпая в хаос по буквам. Все бегущие цифры — только `font-variant-numeric: tabular-nums`
  с `snap: { textContent: 1 }` или десятыми.
- **Глубина и камера.** Оборачивай сцену в `.world` и держи живой масштаб/дрейф (`scale: 1 → 1.03`) или направленный наезд на фокусную точку.
  Фоновый свет/сетка двигается в 2–3 раза медленнее переднего плана (параллакс глубины). В каждый момент в кадре один главный фокус.
