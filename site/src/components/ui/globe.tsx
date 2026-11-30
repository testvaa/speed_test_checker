import earthUrl from "@/assets/earth.jpg";

// звёзды вокруг диска: координаты относительно контейнера 250×250
const stars = [
  { x: -14, y: 24, dur: 3, delay: 0 },
  { x: -26, y: 118, dur: 2.4, delay: 0.6 },
  { x: 262, y: 60, dur: 3.4, delay: 1.1 },
  { x: 250, y: 176, dur: 2.8, delay: 0.3 },
  { x: 44, y: -20, dur: 3.2, delay: 0.9 },
  { x: 168, y: -28, dur: 2.2, delay: 0 },
  { x: 214, y: 262, dur: 3.6, delay: 0.5 },
  { x: 8, y: 258, dur: 2.6, delay: 1.4 },
];
// в em: 1em = 1% диаметра, т.е. 2.5px этой сетки (см. .globe в index.css)
const PX_PER_EM = 2.5;

/** Вращающийся глобус (порт ruixen.ui/globe): полоса текстуры Земли едет под
    круглой маской, объём — внутренними тенями, вокруг мерцают «звёзды».
    Текстура лежит локально (site/src/assets/earth.jpg), без внешних CDN.
    Диаметр задаёт контейнер (--gd в index.css), всё внутри масштабируется
    вместе с ним, поэтому глобус одинаков на любом экране. */
export function Globe() {
  return (
    <div className="globe" aria-hidden>
      {stars.map((s, i) => (
        <span
          key={i}
          className="globe-star"
          style={{
            left: s.x / PX_PER_EM + "em",
            top: s.y / PX_PER_EM + "em",
            "--twinkle-dur": s.dur + "s",
            "--twinkle-delay": s.delay + "s",
          } as React.CSSProperties}
        />
      ))}
      <div className="globe-disc" style={{ backgroundImage: `url(${earthUrl})` }} />
    </div>
  );
}
