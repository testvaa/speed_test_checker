import { NetBackground } from "@/components/NetBackground";
import { DashboardDemo, Benefits, Badges } from "@/components/DashboardDemo";
import { ScrollGlobe, type SGSection } from "@/components/ScrollGlobe";
import { Card } from "@/components/ui/card";
import wifiShot from "@/assets/wifi-analyzer.png";

const GH = "https://github.com/testvaa/speed_test_checker";
const DL_WIN = GH + "/releases/latest/download/SpeedTestTray.exe";
const DL_MAC = GH + "/releases/latest/download/SpeedTestTray-macos-arm64";
const DL_LIN = GH + "/releases/latest/download/SpeedTestTray-linux-x64";

function Header() {
  return (
    <header className="sticky top-0 z-50 border-b border-line bg-[rgba(11,11,12,.86)] backdrop-blur-[8px]">
      {/* те же поля, что у секций (--pad-x), чтобы логотип стоял вровень с заголовком */}
      <div className="w-full px-(--pad-x)">
        <nav aria-label="Основная навигация" className="flex items-center gap-[22px] py-3.5">
          <a className="flex items-center gap-2.5 text-[15px] font-semibold tracking-[.2px] whitespace-nowrap no-underline" href="#">
            <span className="h-[9px] w-[9px] rounded-full bg-ok shadow-[0_0_10px_var(--color-ok)] animate-glow-pulse" />
            Speed Test Tray
          </a>
          <div className="ml-auto hidden gap-5 min-[640px]:flex">
            <a className="text-[13.5px] text-dim no-underline hover:text-txt" href="#dashboard">Статистика</a>
            <a className="text-[13.5px] text-dim no-underline hover:text-txt" href="#pains">Знакомо?</a>
            <a className="text-[13.5px] text-dim no-underline hover:text-txt" href="#solution">Решение</a>
            <a className="text-[13.5px] text-dim no-underline hover:text-txt" href="#start">Быстрый старт</a>
            <a className="text-[13.5px] text-dim no-underline hover:text-txt" href={GH}>GitHub</a>
          </div>
          {/* на узких экранах из меню остаётся только ссылка на репозиторий */}
          <a className="ml-auto text-[13.5px] text-dim no-underline hover:text-txt min-[640px]:hidden" href={GH}>GitHub</a>
        </nav>
      </div>
    </header>
  );
}

const pains = [
  { title: "Видео буксует в самый интересный момент", description: "Кружок буферизации посреди фильма — классика. Но так ли плох канал в этот момент? Никто не знает: замера нет." },
  { title: "Пинг скакнул — и катка проиграна", description: "В играх важна не только скорость, но и задержка и её стабильность. Узнаёте о проблеме постфактум, по своим фрагам." },
  { title: "«До 100 Мбит/с» — только в тарифе", description: "Провайдер обещает максимум. Сколько реально приходит вечером, в час пик — проверить нечем, если только не вручную гонять спидтест." },
  { title: "VPN утром летает, к вечеру еле дышит", description: "Разные локации ведут себя по-разному в разное время суток. Какую включить сейчас — гадание на кофейной гуще." },
];

const solutionFeatures = [
  { title: "Замеры: Cloudflare, M-Lab или LibreSpeed", description: "Три бесплатных сервиса без регистрации и ключей: Cloudflare (по умолчанию — тот же API, что у speed.cloudflare.net), M-Lab NDT7 (тест по времени, ~10 с на направление, скорость отдачи — по замерам ядра на сервере) и LibreSpeed (серверы волонтёров, ближайший выбирается по пингу и запоминается). Переключение — в меню трея, в панели или на дашборде." },
  { title: "Анализ сети с рекомендациями", description: "Диагностика за ~30 секунд: локальная сеть (шлюз, Wi-Fi, MTU), канал провайдера (пинг-профиль, потери), DNS против 1.1.1.1 / 8.8.8.8 / Яндекса / AliDNS и рост задержки под нагрузкой (bufferbloat). Итог — балл здоровья 0–100 и список конкретных рекомендаций; пороги метрик — по ITU-T Y.1541/G.1010 и практике bufferbloat.net." },
  { title: "Wi-Fi-анализатор каналов", description: "Карта загруженности каналов 2.4 и 5 ГГц: видно соседние сети, перегруженные каналы и «свой» канал (на 2.4 ГГц учитывается перекрытие соседних каналов, радарные DFS не предлагаются). Рекомендации — с памятью: «переставь роутер» появляется только когда ваш канал реально просел, переезд на рекомендованный признаётся, а соседи в авторежиме честно распознаются («эфир скачет — пересканируйте позже»). Скан по кнопке, ~5–8 секунд." },
  { title: "Цветная иконка в трее", description: "Зелёная — хорошо, жёлтая — норма, красная — плохо. Границы настраиваются. Во время проверки иконка «оживает» свипом спидометра." },
  { title: "Панель по левому клику", description: "Сводка прямо у курсора, без открытия дашборда: скорость, пинг, потери, трафик за день и живой график последних замеров. Там же настройки — язык, пороги, интервал, уведомления, автозапуск, сервис замера. Закрывается кликом мимо или Escape, рисуется чётко при любом масштабе Windows." },
  { title: "Уведомления", description: "Компактный тост о завершении проверки — как системный: иконка состояния, статус в заголовке, четыре показателя колонками (скорость, пинг, потери, джиттер) и подпись «сеть · сервер · время». Клик по тосту открывает дашборд. Режимы: все / только проблемы / выкл." },
  { title: "Монитор трафика", description: "Текущие скорости каждые 2 секунды, итоги за день и месяц, история ~3 месяца дней и ~2 года месяцев." },
  { title: "Аналитика локаций VPN", description: "Каждый замер запоминает город сервера и AS-сеть — видно, через какой VPN шёл трафик и какая локация быстрее." },
  { title: "ИИ-агент на локальной модели", description: "Чат на дашборде: «сделай замер», «следи за router.local каждые 5 минут», архивы и настройки — модель крутится на вашей машине, ничего не уходит наружу. Агент пользуется настоящими утилитами: пинг с точностью до долей миллисекунды, трассировка маршрута, DNS-запрос, проверка TCP-порта, «кто сейчас потребляет интернет» — и под ответом показывает блок с сырым результатом каждого инструмента. Ход запроса — карточкой: шаги, таймер, длительности." },
  { title: "Автообновление", description: "Приложение само проверяет новый релиз (при запуске и раз в сутки), скачивает бинарник с проверкой контрольной суммы и по кнопке перезапускается — без установщиков и ручных скачиваний. Переключается в трее и на дашборде." },
  { title: "Русский / английский", description: "Кнопка EN/RU на дашборде или пункт в трее — весь интерфейс, уведомления и даже ИИ-агент переключаются на лету. При первой установке язык берётся из системы." },
  { title: "Портативность", description: "Один бинарь (~10 МБ), без установки. Все данные — config.json, traffic.json, history.json — рядом с программой." },
  { title: "Консольные режимы", description: "-once — полный отчёт в консоль без трея, -netmon — диагностика монитора трафика." },
];

// чип кода переносится целиком; если не помещается — ломается внутри, а не
// вылезает за край карточки. vertical-align поднимает коробку чипа так, чтобы
// её центр совпадал с центром строки текста (без этого чип на 2–3 px ниже)
const Code = ({ children }: { children: React.ReactNode }) => (
  <code
    translate="no"
    className="inline-block max-w-full rounded-md border border-[#292930] bg-[#1c1c20] px-1.5 py-0.5 font-mono text-[12.5px] break-all align-[2.5px] text-[#cfcfd4] [box-decoration-break:clone]"
  >
    {children}
  </code>
);

const startFeatures = [
  {
    title: "1 · Скачайте и запустите",
    description: (
      <>Возьмите бинарь под свою ОС из последнего релиза: <Code>SpeedTestTray.exe</Code> (Windows),{" "}
        <Code>SpeedTestTray-macos-arm64</Code> (Apple Silicon) или <Code>SpeedTestTray-linux-x64</Code> — установки нет.
        На Linux сделайте файл исполняемым; если SmartScreen предупредит о неизвестном издателе: «Подробнее → Выполнить в любом случае».</>
    ),
  },
  {
    title: "2 · Первая проверка — сразу",
    description: "Иконка появится в трее, проверка выполнится автоматически. Цвет иконки — вердикт: зелёный / жёлтый / красный. Левый клик — компактная панель у курсора, правый — полное меню: результаты, трафик, интервалы, настройки.",
  },
  {
    title: "3 · Откройте дашборд",
    description: (
      <>Меню трея → «🖥 Открыть дашборд» — или зайдите на <Code>127.0.0.1:8787</Code>. Живой график, история,
        аналитика локаций VPN и чат с ИИ-агентом уже собираются.</>
    ),
  },
];

const details: [string, React.ReactNode][] = [
  ["Платформы", "Windows x64 · Linux x64/arm64 · macOS arm64/x64 — готовые бинари в релизах"],
  ["Замеры", "три сервиса на выбор: Cloudflare (speed.cloudflare.com: /meta, TTFB-пробы, __down/__up, оценка потерь; при 429 автопроверки уходят в паузу с нарастающим интервалом ×3…×9, до 4 ч), M-Lab (NDT7 поверх WebSocket, ~10 с на направление, скорость отдачи — по серверным замерам TCPInfo, IP — глазами сервера; результаты с IP M-Lab публикует как открытые данные) и LibreSpeed (серверы волонтёров из публичного списка, ближайший — по пингу, выбор помнится 6 часов, при сбое — следующий); общий лимит проверки — 5 минут"],
  ["Анализ сети", "шлюз и маршрут по умолчанию (GetBestRoute / ip route), Wi-Fi сигнал (netsh), пинг-профиль (RFC 3550 джиттер), системный DNS против 1.1.1.1 / 8.8.8.8 / 77.88.8.8 (Яндекс) / 223.5.5.5 (AliDNS), задержка под нагрузкой (шкала A–F)"],
  ["Wi-Fi-анализатор", "карта каналов 2.4/5 ГГц по кнопке: WlanScan (wlanapi) + netsh mode=bssid, загруженность канала = Σ громкость соседей × их перекрытие, рекомендация — самый свободный из 1/6/11 и не-DFS каналов 5 ГГц с гистерезисом (порог загрузки, запас, устойчивость победителя между сканами, детект авторежима соседей); округлая иконка подчёркивает «ваш» канал"],
  ["Кто потребляет интернет", "процессы и соединения с обратным DNS; поиск, сортировка и фильтры (активные, без loopback)"],
  ["Интервал проверок", "1 · 5 · 10 · 15 · 30 · 60 минут — из меню трея"],
  ["Объём теста", "загрузка 5–100 МБ, отдача 2–50 МБ — на ваш трафик"],
  ["Зоны и уведомления", "границы «плохо/хорошо»; тосты: все / только проблемы / выкл; оформление как у системных: круглая иконка состояния, заголовок со статусом, колонки показателей (до 4), подпись «сеть · сервер · время»; клик по тосту открывает дашборд"],
  ["Панель трея", "левый клик по иконке — флайаут 340×510 на WebView2 (вшит в exe, без CGO): сводка, график последних замеров, настройки; закрывается кликом мимо или Escape; чёткая отрисовка при масштабах 125–175 % (per-monitor DPI)"],
  ["Монитор трафика", "счётчики сетевых интерфейсов (gopsutil), опрос раз в 2 с"],
  ["ИИ-агент", "локальная LFM3-1.7B через llama.cpp (Metal/Vulkan/CPU), инструменты: замер, пинг (дробные мс, «‹1 мс»), трассировка (ICMP + TTL, на unix traceroute), nslookup, проверка TCP-порта, «кто потребляет интернет» (общий сборщик с карточкой процессов), наблюдение за хостами, архив, настройки; ход запроса — карточкой со шагами, сырые результаты инструментов — в чате под ответом"],
  ["Автообновление", "сверка с релизами GitHub (запуск + раз в сутки), скачивание с проверкой .sha256, подмена exe и перезапуск; тумблер в трее и на дашборде"],
  ["Язык интерфейса", "русский / английский — кнопка EN/RU на дашборде, Настройки → Язык в трее; по умолчанию — язык системы"],
  ["Дашборд", "встроенная страница (go:embed), HTTP только на 127.0.0.1:8787+"],
  ["Данные", "config.json · traffic.json · history.json — рядом с exe, переносятся копированием; история до 200 проверок"],
  ["Сборка из исходников", 'go build -trimpath -ldflags "-s -w -H=windowsgui" -o SpeedTestTray.exe . (Windows; Linux/macOS собирает CI)'],
  ["Лицензия", <a key="lic" className="text-[#7ce3b8] no-underline" href="https://creativecommons.org/licenses/by-nc/4.0/deed.ru">CC BY-NC 4.0</a>],
];

// пары «ключ — значение»: от 768px в две колонки, на узких экранах ключ
// стоит подписью над значением (см. .details-list в index.css)
const DetailsList = () => (
  <Card className="w-full p-4 text-left sm:p-[22px]">
    <dl className="details-list">
      {details.map(([k, v]) => (
        <div key={k as string} className="details-row">
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  </Card>
);

const sections: SGSection[] = [
  {
    id: "hero",
    badge: "вопрос на засыпку",
    title: "Насколько вы уверены",
    subtitle: "в интернете, которым пользуетесь?",
    align: "left",
    description: (
      <>Стриминг в 4K, облачные игры, видеозвонки, гигабайты обновлений — требования к каналу всё выше. Но действительно
        ли ваш интернет <b className="font-medium text-[#c9c9cf]">достаточно качественный</b> и соответствует тому, что вы
        от него ждёте — и за что платите провайдеру? Скорость в тарифе — это обещание. Реальность можно только{" "}
        <i className="not-italic text-ok">измерить</i>.</>
    ),
    actions: [
      { label: "Измерить свой канал", href: DL_WIN, variant: "primary" },
      { label: "Репозиторий на GitHub", href: GH },
    ],
    children: <Badges />,
  },
  {
    id: "dashboard",
    badge: "статистика",
    title: "Статистика вместо ощущений",
    align: "center",
    size: "lg",
    description: (
      <>Speed Test Tray живёт в трее и собирает всё это сам. Дашборд поднимается на <Code>127.0.0.1:8787</Code> и
        открывается из меню трея — только с вашего компьютера, наружу ничего не торчит. Ниже — как он выглядит
        (демо-данные).</>
    ),
    children: (
      <div className="sg-demo space-y-8">
        <DashboardDemo />
        <figure className="mx-auto w-full max-w-[880px] space-y-2">
          <img
            src={wifiShot}
            alt="Wi-Fi-анализатор в дашборде: каналы 2,4 и 5 ГГц полосками загруженности, свой канал 6 выделен рамкой, рекомендация — канал 1"
            className="w-full rounded-xl border border-line bg-panel"
            loading="lazy"
          />
          <figcaption className="text-center font-mono text-[12px] text-dimmer">
            Wi-Fi-анализатор в том же дашборде (демо-данные): канал 6 — самый забитый, программа предлагает канал 1 и переезд на 5 ГГц
          </figcaption>
        </figure>
        <Benefits />
      </div>
    ),
  },
  {
    id: "pains",
    badge: "знакомо?",
    title: "Когда интернет подводит, это всегда заметно",
    align: "right",
    description:
      "Проблема в том, что «кажется медленным» нельзя принести провайдеру — да и самому себе не докажешь. Ощущения — не аргумент. Аргумент — регулярные замеры и статистика.",
    features: pains,
  },
  {
    id: "solution",
    badge: "решение",
    title: "Speed Test Tray",
    subtitle: "контроль канала на автопилоте",
    align: "left",
    description:
      "Маленькая утилита для Windows, macOS и Linux живёт в трее и сама, по расписанию, отвечает на все вопросы выше — цифрами: регулярно проверяет канал через API Cloudflare, копит статистику локально, подсказывает лучшую локацию VPN и сообщает о проблемах уведомлениями.",
    features: solutionFeatures,
  },
  {
    id: "start",
    badge: "быстрый старт",
    title: "Три шага до первого замера",
    align: "center",
    size: "md",
    features: startFeatures,
  },
  {
    id: "details",
    badge: "под капотом",
    title: "Технические детали и настройки",
    align: "left",
    size: "lg",
    children: <DetailsList />,
  },
  {
    id: "download",
    badge: "скачать",
    title: "Чему верить: тарифу или факту",
    align: "center",
    description:
      "Скачайте Speed Test Tray — и уже через минуту у вас будет первый честный замер, а через неделю — статистика, с которой можно разговаривать с провайдером.",
    actions: [
      { label: "Windows · exe (~10 МБ)", href: DL_WIN, variant: "primary" },
      { label: "macOS · arm64", href: DL_MAC },
      { label: "Linux · x64", href: DL_LIN },
      { label: "Все релизы", href: GH + "/releases" },
    ],
  },
];

function Footer() {
  const a = "text-dim no-underline hover:text-txt";
  return (
    <footer className="relative z-20 mt-5 border-t border-line bg-base pb-11 pt-7">
      <div className="flex w-full flex-wrap items-center gap-x-[18px] gap-y-2 px-(--pad-x) font-mono text-[12.5px] text-dimmer">
        <span>Speed Test Tray · v1.8.4 · Windows / macOS / Linux · RU / EN</span>
        <a className={a} href={GH}>GitHub</a>
        <a className={a} href={GH + "/releases"}>Релизы</a>
        <a className={a} href={GH + "/issues"}>Issues</a>
        <a className={a} href="https://creativecommons.org/licenses/by-nc/4.0/deed.ru">CC BY-NC 4.0</a>
        <span className="ml-auto">написано на Go · React + Tailwind · графики — canvas</span>
      </div>
    </footer>
  );
}

export default function App() {
  return (
    <>
      <NetBackground />
      <Header />
      <main className="relative">
        <ScrollGlobe sections={sections} />
      </main>
      <Footer />
    </>
  );
}
