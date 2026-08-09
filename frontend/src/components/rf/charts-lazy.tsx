import { lazy, Suspense, type ComponentProps } from "react";
import { Skeleton } from "@/components/ui/skeleton";
import type {
  LivePriceSpark as LivePriceSparkComponent,
  LivePriceChart as LivePriceChartComponent,
  MotilalPriceChart as MotilalPriceChartComponent,
} from "./charts";

// recharts (the AreaChart implementation behind all three of these) is its
// own ~95 KB chunk and was the largest single contributor to Total Blocking
// Time on the dashboard, which renders one of these per watchlist row on
// first paint. Deferring the import behind Suspense moves that parse/eval
// cost off the critical path -- it still loads within the same tick, just
// after the shell has painted, instead of blocking hydration.
const LazyLivePriceSpark = lazy(() =>
  import("./charts").then((m) => ({ default: m.LivePriceSpark })),
);
const LazyLivePriceChart = lazy(() =>
  import("./charts").then((m) => ({ default: m.LivePriceChart })),
);
const LazyMotilalPriceChart = lazy(() =>
  import("./charts").then((m) => ({ default: m.MotilalPriceChart })),
);

export function LivePriceSpark(props: ComponentProps<typeof LivePriceSparkComponent>) {
  return (
    <Suspense fallback={<Skeleton style={{ height: props.height ?? 40 }} className="w-full" />}>
      <LazyLivePriceSpark {...props} />
    </Suspense>
  );
}

export function LivePriceChart(props: ComponentProps<typeof LivePriceChartComponent>) {
  return (
    <Suspense fallback={<Skeleton style={{ height: props.height ?? 320 }} className="w-full" />}>
      <LazyLivePriceChart {...props} />
    </Suspense>
  );
}

export function MotilalPriceChart(props: ComponentProps<typeof MotilalPriceChartComponent>) {
  return (
    <Suspense fallback={<Skeleton style={{ height: props.height ?? 320 }} className="w-full" />}>
      <LazyMotilalPriceChart {...props} />
    </Suspense>
  );
}
