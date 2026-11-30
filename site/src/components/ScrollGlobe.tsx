import React, { useCallback, useEffect, useRef, useState } from "react";
import { cn } from "@/lib/utils";
import { Globe } from "@/components/ui/globe";
import { Button } from "@/components/ui/button";

// ScrollGlobe: скролл-лендинг с «живым» глобусом на фоне. Глобус фиксирован
// и перелетает по точкам при смене активной секции; справа — точки-навигации,
// сверху — полоса прогресса. Порт 21st.dev ScrollGlobe на тему сайта.
// Позиции глобуса, ширина колонок и отступы между блоками заданы в CSS
// (index.css, «Раскладка лендинга») — там же все правила под ширину экрана.

export interface SGFeature {
  title: string;
  description: React.ReactNode;
}

export interface SGAction {
  label: string;
  href: string;
  variant?: "primary" | "default";
}

export interface SGSection {
  id: string;
  badge?: string;
  title: string;
  subtitle?: string;
  description?: React.ReactNode;
  align?: "left" | "center" | "right";
  /** Ширина колонки: sm (по умолчанию), md и lg — для секций по центру. */
  size?: "sm" | "md" | "lg";
  features?: SGFeature[];
  actions?: SGAction[];
  children?: React.ReactNode;
}

export function ScrollGlobe({
  sections,
  className,
}: {
  sections: SGSection[];
  className?: string;
}) {
  const [activeSection, setActiveSection] = useState(0);
  const [scrollProgress, setScrollProgress] = useState(0);
  const sectionRefs = useRef<(HTMLElement | null)[]>([]);
  const animationFrameId = useRef(0);

  // активная секция = ближайшая к центру экрана; глобус летит к её точке
  const updateScrollPosition = useCallback(() => {
    const scrollTop = window.pageYOffset;
    const docHeight = document.documentElement.scrollHeight - window.innerHeight;
    setScrollProgress(Math.min(Math.max(docHeight > 0 ? scrollTop / docHeight : 0, 0), 1));

    const viewportCenter = window.innerHeight / 2;
    let newActiveSection = 0;
    let minDistance = Infinity;
    sectionRefs.current.forEach((ref, index) => {
      if (!ref) return;
      const rect = ref.getBoundingClientRect();
      // центр экрана внутри секции — она активна сразу (важно для секций
      // выше одного экрана: центр-в-центр там доскроллить)
      const distance =
        rect.top <= viewportCenter && rect.bottom >= viewportCenter
          ? 0
          : Math.abs(rect.top + rect.height / 2 - viewportCenter);
      if (distance < minDistance) {
        minDistance = distance;
        newActiveSection = index;
      }
    });

    setActiveSection(newActiveSection);
  }, []);

  // троттлинг скролла и ресайза через requestAnimationFrame
  useEffect(() => {
    let ticking = false;
    const handleScroll = () => {
      if (!ticking) {
        animationFrameId.current = requestAnimationFrame(() => {
          updateScrollPosition();
          ticking = false;
        });
        ticking = true;
      }
    };
    window.addEventListener("scroll", handleScroll, { passive: true });
    window.addEventListener("resize", handleScroll);
    updateScrollPosition();
    return () => {
      window.removeEventListener("scroll", handleScroll);
      window.removeEventListener("resize", handleScroll);
      cancelAnimationFrame(animationFrameId.current);
    };
  }, [updateScrollPosition]);

  const scrollToSection = (index: number) => {
    const reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    sectionRefs.current[index]?.scrollIntoView({ behavior: reduce ? "auto" : "smooth", block: "center" });
  };

  return (
    <div
      className={cn("relative w-full min-h-screen overflow-x-clip bg-transparent text-txt", className)}
    >
      {/* полоса прогресса */}
      <div className="fixed top-0 left-0 z-[60] h-0.5 w-full bg-gradient-to-r from-line/20 via-line/40 to-line/20">
        <div
          className="h-full bg-gradient-to-r from-[#34d399] via-[#38bdf8] to-[#6b8aad] will-change-transform"
          style={{
            transform: `scaleX(${scrollProgress})`,
            transformOrigin: "left center",
            transition: "transform 0.15s ease-out",
            filter: "drop-shadow(0 0 2px rgba(56,189,248,0.35))",
          }}
        />
      </div>

      {/* точки-навигация справа: показываются от 1024px, когда для них есть полоса */}
      <nav className="sg-nav fixed top-1/2 right-4 z-40 -translate-y-1/2 2xl:right-10" aria-label="Разделы страницы">
        <ul className="space-y-5 2xl:space-y-6">
          {sections.map((section, index) => (
            <li key={section.id} className="sg-nav-item group relative">
              <span
                className={cn(
                  "sg-nav-label absolute top-1/2 right-full mr-3 -translate-y-1/2 rounded-md border border-line/60 bg-base/95 px-3 py-1.5",
                  "text-xs font-medium text-txt shadow-xl backdrop-blur-md",
                  activeSection === index && "is-active",
                )}
              >
                {section.badge || `Секция ${index + 1}`}
              </span>
              <button
                type="button"
                onClick={() => scrollToSection(index)}
                aria-label={section.badge || `Секция ${index + 1}`}
                aria-current={activeSection === index ? "true" : undefined}
                className={cn(
                  "relative block h-3 w-3 cursor-pointer rounded-full border-2 transition-colors duration-300 [touch-action:manipulation]",
                  "hover:scale-125 hover:bg-[#34d399]/10 hover:border-[#34d399]/60",
                  activeSection === index
                    ? "border-[#34d399] bg-[#34d399] shadow-lg"
                    : "border-dim/40 bg-transparent",
                )}
              />
            </li>
          ))}
        </ul>
        <div
          aria-hidden
          className="absolute top-0 bottom-0 left-1/2 -z-10 w-px -translate-x-1/2 bg-gradient-to-b from-transparent via-[#34d399]/20 to-transparent"
        />
      </nav>

      {/* глобус: от 1024px фиксирован и перелетает между секциями; на узких
          экранах статичен — в герое над заголовком и горизонтом в финале */}
      <div className="sg-globe" data-active={sections[activeSection]?.id}>
        <Globe />
      </div>

      {/* секции */}
      {sections.map((section, index) => {
        const Heading = index === 0 ? "h1" : "h2";
        return (
          <section
            key={section.id}
            id={section.id}
            ref={(el) => {
              sectionRefs.current[index] = el;
            }}
            data-align={section.align ?? "left"}
            data-first={index === 0 ? "" : undefined}
            className={cn(
              "sg-section",
              section.align === "center" && "items-center text-center",
              section.align === "right" && "items-start text-left lg:items-end lg:text-right",
            )}
          >
            {index === sections.length - 1 && (
              <div className="sg-globe sg-globe--end" aria-hidden>
                <Globe />
              </div>
            )}
            <div
              className={cn(
                "sg-content",
                section.size === "lg" && "sg-content--lg",
                section.size === "md" && "sg-content--md",
              )}
            >
              <Heading className="sg-title">
                <span className="block bg-gradient-to-r from-txt via-txt to-txt/80 bg-clip-text text-transparent">
                  {section.title}
                </span>
                {section.subtitle && <span className="sg-title-sub">{section.subtitle}</span>}
              </Heading>

              {section.description && (
                <div className="sg-desc">
                  <p>{section.description}</p>
                </div>
              )}

              {index === 0 && (
                <ul className="sg-hints">
                  <li>
                    <span className="h-1 w-1 animate-pulse rounded-full bg-ok motion-reduce:animate-none" />
                    живой глобус
                  </li>
                  <li>
                    <span className="h-1 w-1 animate-pulse rounded-full bg-ok [animation-delay:0.5s] motion-reduce:animate-none" />
                    листайте вниз
                  </li>
                </ul>
              )}

              {section.features && section.features.length > 0 && (
                <div className="sg-features">
                  {section.features.map((feature) => (
                    <div
                      key={feature.title}
                      className={cn(
                        "sg-card group flex items-start gap-3 rounded-lg border border-line bg-panel/80 p-4 backdrop-blur-sm",
                        "hover:-translate-y-0.5 hover:border-[#34d399]/20 hover:shadow-lg hover:shadow-[#34d399]/5",
                        "sm:gap-4 sm:p-5",
                      )}
                    >
                      <div className="mt-1.5 h-1.5 w-1.5 flex-none rounded-full bg-[#34d399]/60 transition-colors group-hover:bg-[#34d399] sm:mt-2 sm:h-2 sm:w-2" />
                      <div className="min-w-0 flex-1 space-y-1.5 sm:space-y-2">
                        {/* text-[16px], а не text-base: в теме проекта base — цвет фона */}
                        <h3 className="text-[16px] font-semibold sm:text-lg">{feature.title}</h3>
                        <p className="text-sm leading-relaxed text-dim sm:text-[16px]">{feature.description}</p>
                      </div>
                    </div>
                  ))}
                </div>
              )}

              {section.children}

              {section.actions && section.actions.length > 0 && (
                <div
                  className={cn(
                    "sg-actions flex flex-col flex-wrap gap-3 sm:flex-row sm:gap-4",
                    section.align === "center" && "sm:justify-center",
                    section.align === "right" && "sm:justify-end",
                  )}
                >
                  {section.actions.map((action) => (
                    <Button key={action.label} href={action.href} variant={action.variant || "default"}>
                      {action.label}
                    </Button>
                  ))}
                </div>
              )}
            </div>
          </section>
        );
      })}
    </div>
  );
}
