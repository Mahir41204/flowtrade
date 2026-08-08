import { useEffect, useRef } from "react";
import { cssVarAsRgb, withAlpha } from "@/lib/chart-colors";

/**
 * Ambient decoration for the hero, not a chart of anything real -- three
 * faint layered lines drifting left at different speeds/amplitudes,
 * evoking overlapping price series without claiming to plot data. Replaces
 * the single static gradient blur blob the hero used before. Freezes on
 * one still frame under prefers-reduced-motion instead of skipping
 * rendering entirely, so the texture is still present, just not moving.
 */
export function MarketTextureCanvas({ className }: { className?: string }) {
  const ref = useRef<HTMLCanvasElement>(null);

  useEffect(() => {
    const canvas = ref.current;
    if (!canvas) return;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;

    const colors = [
      withAlpha(cssVarAsRgb("--chart-1", "#5fd0a8"), 0.16),
      withAlpha(cssVarAsRgb("--chart-2", "#5b8def"), 0.11),
      withAlpha(cssVarAsRgb("--chart-1", "#5fd0a8"), 0.07),
    ];
    const reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

    let width = 0;
    let height = 0;
    const dpr = Math.min(window.devicePixelRatio || 1, 2);

    function resize() {
      const parent = canvas!.parentElement;
      width = parent ? parent.clientWidth : window.innerWidth;
      height = parent ? parent.clientHeight : 480;
      canvas!.width = width * dpr;
      canvas!.height = height * dpr;
      canvas!.style.width = `${width}px`;
      canvas!.style.height = `${height}px`;
      ctx!.setTransform(dpr, 0, 0, dpr, 0, 0);
    }

    function pathY(
      x: number,
      t: number,
      amp: number,
      freq: number,
      phase: number,
      baseline: number,
    ) {
      return (
        baseline +
        Math.sin(x * freq + t + phase) * amp +
        Math.sin(x * freq * 2.3 + t * 1.4) * (amp * 0.25)
      );
    }

    function drawFrame(t: number) {
      ctx!.clearRect(0, 0, width, height);
      const lines = [
        { amp: height * 0.09, freq: 0.006, phase: 0, baseline: height * 0.35, width: 1.5 },
        { amp: height * 0.13, freq: 0.0045, phase: 2.1, baseline: height * 0.58, width: 1.5 },
        { amp: height * 0.07, freq: 0.008, phase: 4.4, baseline: height * 0.78, width: 1 },
      ];
      lines.forEach((line, i) => {
        ctx!.beginPath();
        for (let x = 0; x <= width; x += 6) {
          const y = pathY(x, t, line.amp, line.freq, line.phase, line.baseline);
          if (x === 0) ctx!.moveTo(x, y);
          else ctx!.lineTo(x, y);
        }
        ctx!.strokeStyle = colors[i];
        ctx!.lineWidth = line.width;
        ctx!.stroke();
      });
    }

    resize();
    let raf = 0;
    if (reduceMotion) {
      drawFrame(0);
    } else {
      let t = 0;
      const animate = () => {
        t += 0.006;
        drawFrame(t);
        raf = requestAnimationFrame(animate);
      };
      raf = requestAnimationFrame(animate);
    }

    const ro = new ResizeObserver(() => {
      resize();
      if (reduceMotion) drawFrame(0);
    });
    if (canvas.parentElement) ro.observe(canvas.parentElement);

    return () => {
      if (raf) cancelAnimationFrame(raf);
      ro.disconnect();
    };
  }, []);

  return (
    <canvas
      ref={ref}
      aria-hidden="true"
      className={className}
      style={{ position: "absolute", inset: 0, pointerEvents: "none" }}
    />
  );
}
