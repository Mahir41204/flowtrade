import { createFileRoute, Link } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { strategiesApi } from "@/lib/api/resources";
import { useAuthUser, useFeatureFlag } from "@/lib/use-auth";
import { FLAG_CUSTOM_STRATEGY_BUILDER, FLAG_AI_RECOMMENDATIONS } from "@/lib/feature-flags";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { StrategyDetailBody } from "@/components/rf/strategy-detail";
import { pct, inr } from "@/lib/format";
import { Input } from "@/components/ui/input";
import {
  Search,
  Heart,
  ArrowRight,
  Filter,
  Blend,
  GraduationCap,
  Wrench,
  Sparkles,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/_authenticated/app/marketplace/")({
  component: Marketplace,
});

// Every strategy's backend Category (see database/seed.go) rolls up into
// exactly one of these six families, grouped by what the strategy actually
// reads to make a decision -- price strength, a range breakout, a dip, risk
// level, fundamentals, or a calendar/time edge -- not by performance. Order
// is alphabetical on purpose: this list must never read as a ranking.
const FAMILY_ORDER = [
  "Breakout",
  "Mean Reversion",
  "Session Timing",
  "Trend & Momentum",
  "Value & Quality",
  "Volatility & Defensive",
] as const;
type Family = (typeof FAMILY_ORDER)[number];

const CATEGORY_TO_FAMILY: Record<string, Family> = {
  Momentum: "Trend & Momentum",
  "Trend Following": "Trend & Momentum",
  "Sector Rotation": "Trend & Momentum",
  "ETF Rotation": "Trend & Momentum",
  Breakout: "Breakout",
  "Mean Reversion": "Mean Reversion",
  Volatility: "Volatility & Defensive",
  "Portfolio Allocation": "Volatility & Defensive",
  Value: "Value & Quality",
  Quality: "Value & Quality",
  "Session Timing": "Session Timing",
  Seasonality: "Session Timing",
};
// A category this map doesn't know about (a future strategy added without
// updating it) still gets a home instead of silently vanishing from the
// marketplace.
const OTHER_FAMILY = "Other" as const;
function familyOf(category: string): Family | typeof OTHER_FAMILY {
  return CATEGORY_TO_FAMILY[category] ?? OTHER_FAMILY;
}

const FAMILY_BLURB: Record<Family | typeof OTHER_FAMILY, string> = {
  Breakout: "Enters when price pushes past a defined range.",
  "Mean Reversion": "Buys short-term dips or oversold moves.",
  "Session Timing": "Built around a specific time-of-day or calendar edge.",
  "Trend & Momentum": "Follows strength already in motion.",
  "Value & Quality": "Ranks businesses on financial fundamentals. Paper mode only.",
  "Volatility & Defensive": "Manages exposure by risk level rather than picking a direction.",
  Other: "Strategies not yet assigned to a group.",
};

const RISKS = ["All", "low", "medium", "high"];

// "Most liked" mirrors a Reels/Shorts-style sort by public approval --
// Strategy.like_count (see handlers.likeCountsByStrategy), not a 5-star
// average. "Name" stays the default so the list doesn't reorder itself the
// moment someone likes something.
const SORTS = [
  { value: "name", label: "Name" },
  { value: "likes", label: "Most liked" },
] as const;
type SortMode = (typeof SORTS)[number]["value"];

function Marketplace() {
  const { user } = useAuthUser();
  // Phase 2 features, gated by a live DB flag an admin can flip from the
  // System tab without a redeploy -- see requirePhase2Gate (backend/
  // internal/api/handlers/bind.go), which is the actual enforcement; this
  // just avoids offering a control that can only 403.
  const canBuild = useFeatureFlag(FLAG_CUSTOM_STRATEGY_BUILDER);
  const canSeeRecommendations = useFeatureFlag(FLAG_AI_RECOMMENDATIONS);
  const qc = useQueryClient();
  const [q, setQ] = useState("");
  const [cat, setCat] = useState("All");
  const [risk, setRisk] = useState("All");
  const [sort, setSort] = useState<SortMode>("name");
  const [beginnerOnly, setBeginnerOnly] = useState(false);
  const [detailId, setDetailId] = useState<string | null>(null);

  const { data: strategies } = useQuery({
    queryKey: ["marketplace"],
    queryFn: () => strategiesApi.listPublic(),
  });
  const { data: favs } = useQuery({
    queryKey: ["favs", user?.id],
    queryFn: () => strategiesApi.favorites(),
    enabled: !!user,
  });
  const { data: mine } = useQuery({
    queryKey: ["my-strategies", user?.id],
    queryFn: () => strategiesApi.mine(),
    enabled: !!user,
  });
  const { data: recommendations } = useQuery({
    queryKey: ["recommendations", user?.id],
    queryFn: () => strategiesApi.recommendations(),
    enabled: !!user && canSeeRecommendations,
  });

  const favIds = new Set((favs ?? []).filter((f) => f.is_favorite).map((f) => f.strategy_id));

  const filtered = useMemo(() => {
    const matches = (strategies ?? []).filter((s) => {
      if (beginnerOnly && !s.beginner_friendly) return false;
      if (cat !== "All" && familyOf(s.category) !== cat) return false;
      if (risk !== "All" && s.risk_level !== risk) return false;
      if (q && !`${s.name} ${s.description}`.toLowerCase().includes(q.toLowerCase())) return false;
      return true;
    });
    return sort === "likes"
      ? matches.sort((a, b) => (b.like_count ?? 0) - (a.like_count ?? 0))
      : matches.sort((a, b) => a.name.localeCompare(b.name));
  }, [strategies, cat, risk, q, beginnerOnly, sort]);

  // Grouped by family for display -- FAMILY_ORDER (alphabetical, not a
  // ranking) first, then "Other" last for anything unmapped, and only
  // groups with at least one match after filtering are shown.
  const grouped = useMemo(() => {
    const byFamily = new Map<string, typeof filtered>();
    for (const s of filtered) {
      const fam = familyOf(s.category);
      const bucket = byFamily.get(fam);
      if (bucket) bucket.push(s);
      else byFamily.set(fam, [s]);
    }
    const order = [...FAMILY_ORDER, OTHER_FAMILY];
    return order
      .map((fam) => ({ family: fam, items: byFamily.get(fam) ?? [] }))
      .filter((g) => g.items.length > 0);
  }, [filtered]);

  const beginnerStrategies = useMemo(
    () => (strategies ?? []).filter((s) => s.beginner_friendly),
    [strategies],
  );

  async function toggleFav(strategyId: string) {
    if (!user) return;
    await strategiesApi.toggleFavorite(strategyId);
    qc.invalidateQueries({ queryKey: ["favs", user.id] });
    // The like COUNT shown on each card comes from the marketplace list
    // itself (Strategy.like_count), not the favs query above -- without
    // this, liking/unliking wouldn't move the number until an unrelated
    // refetch happened to occur.
    qc.invalidateQueries({ queryKey: ["marketplace"] });
  }

  return (
    <>
      <PageHeader
        title="Strategy Marketplace"
        subtitle="These are our recommended strategies, grouped by how each one reads the market -- each running on real market data."
        actions={
          <>
            {canBuild && (
              <Link to="/app/marketplace/build">
                <Button variant="outline" size="sm">
                  <Wrench className="mr-1.5 h-3.5 w-3.5" /> Build your own
                </Button>
              </Link>
            )}
            <Link to="/app/marketplace/combine">
              <Button variant="outline" size="sm">
                <Blend className="mr-1.5 h-3.5 w-3.5" /> Combine strategies
              </Button>
            </Link>
          </>
        }
      />
      <PageBody>
        <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
          <div className="relative w-full md:w-96">
            <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="Search strategies…"
              className="pl-9"
            />
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Filter className="h-4 w-4 text-muted-foreground" />
            <button
              onClick={() => setBeginnerOnly((v) => !v)}
              className={cn(
                "flex items-center gap-1.5 rounded-md border px-3 py-1.5 text-sm",
                beginnerOnly
                  ? "border-primary bg-primary/10 text-primary"
                  : "border-input bg-surface text-muted-foreground hover:text-foreground",
              )}
            >
              <GraduationCap className="h-3.5 w-3.5" /> Beginner friendly
            </button>
            <select
              value={cat}
              onChange={(e) => setCat(e.target.value)}
              className="rounded-md border border-input bg-surface px-3 py-1.5 text-sm"
            >
              <option value="All">All groups</option>
              {FAMILY_ORDER.map((c) => (
                <option key={c} value={c}>
                  {c}
                </option>
              ))}
            </select>
            <select
              value={risk}
              onChange={(e) => setRisk(e.target.value)}
              className="rounded-md border border-input bg-surface px-3 py-1.5 text-sm"
            >
              {RISKS.map((r) => (
                <option key={r} value={r}>
                  {r === "All" ? "All risk" : r}
                </option>
              ))}
            </select>
            <select
              value={sort}
              onChange={(e) => setSort(e.target.value as SortMode)}
              className="rounded-md border border-input bg-surface px-3 py-1.5 text-sm"
            >
              {SORTS.map((s) => (
                <option key={s.value} value={s.value}>
                  Sort: {s.label}
                </option>
              ))}
            </select>
          </div>
        </div>

        {canSeeRecommendations && recommendations && recommendations.length > 0 && (
          <Section
            title="Recommended for you"
            subtitle="Scored off what you already run and favorite -- not a ranking of the whole marketplace."
          >
            <div className="grid gap-3 p-4 sm:grid-cols-2 lg:grid-cols-3">
              {recommendations.map((s) => (
                <div
                  key={s.id}
                  className="flex flex-col rounded-lg border border-border bg-card p-4"
                >
                  <div className="flex items-center gap-1.5 text-[10px] uppercase tracking-widest text-muted-foreground">
                    <Sparkles className="h-3 w-3 text-primary" /> {s.reason}
                  </div>
                  <h4 className="mt-1.5 text-sm font-medium">{s.name}</h4>
                  <p className="mt-1 line-clamp-2 text-xs text-muted-foreground">{s.description}</p>
                  <div className="mt-3 flex gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      className="flex-1"
                      onClick={() => setDetailId(s.id)}
                    >
                      Details
                    </Button>
                    <Link to="/app/deploy/$id" params={{ id: s.id }} className="flex-1">
                      <Button size="sm" className="w-full gradient-primary text-primary-foreground">
                        Deploy
                      </Button>
                    </Link>
                  </div>
                </div>
              ))}
            </div>
          </Section>
        )}

        {grouped.map(({ family, items }) => (
          <Section
            key={family}
            title={family}
            subtitle={FAMILY_BLURB[family as Family | typeof OTHER_FAMILY]}
          >
            <div className="grid gap-4 p-4 md:grid-cols-2 lg:grid-cols-3">
              {items.map((s) => {
                const stats = s.stats;
                const backtested = stats.cagr !== undefined && stats.sharpe !== undefined;
                const fav = favIds.has(s.id);
                return (
                  <div
                    key={s.id}
                    className="group flex flex-col rounded-xl border border-border bg-card p-5 transition-all hover:border-border-strong hover:shadow-lg hover:shadow-primary/5"
                  >
                    <div className="mb-3 flex items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="rounded-full border border-border bg-surface px-2 py-0.5 text-[10px] uppercase tracking-widest text-muted-foreground">
                          {s.category}
                        </span>
                        {s.beginner_friendly && (
                          <span className="flex items-center gap-1 rounded-full border border-primary/30 bg-primary/10 px-2 py-0.5 text-[10px] uppercase tracking-widest text-primary">
                            <GraduationCap className="h-2.5 w-2.5" /> Beginner
                          </span>
                        )}
                      </div>
                      <button
                        aria-label={fav ? "Unlike" : "Like"}
                        onClick={() => toggleFav(s.id)}
                        className={cn(
                          "flex items-center gap-1 text-xs text-muted-foreground hover:text-primary",
                          fav && "text-primary",
                        )}
                      >
                        <Heart className={cn("h-4 w-4", fav && "fill-primary text-primary")} />
                        <span className="num">{s.like_count ?? 0}</span>
                      </button>
                    </div>
                    <h3 className="text-lg font-medium">{s.name}</h3>
                    <p className="mt-1 line-clamp-2 text-sm text-muted-foreground">
                      {s.description}
                    </p>
                    {backtested ? (
                      <div className="mt-4 grid grid-cols-3 gap-2 border-t border-border pt-4 text-xs">
                        <div>
                          <p className="text-muted-foreground">CAGR</p>
                          <p
                            className={cn(
                              "num font-medium",
                              (stats.cagr ?? 0) >= 0 ? "text-success" : "text-destructive",
                            )}
                          >
                            {pct(stats.cagr ?? 0, 1)}
                          </p>
                        </div>
                        <div>
                          <p className="text-muted-foreground">Sharpe</p>
                          <p className="num font-medium">{(stats.sharpe ?? 0).toFixed(2)}</p>
                        </div>
                        <div>
                          <p className="text-muted-foreground">Max DD</p>
                          <p className="num font-medium text-destructive">
                            {pct(stats.max_dd ?? 0, 1, false)}
                          </p>
                        </div>
                      </div>
                    ) : null}
                    {backtested && (
                      // Backtest figures are real replays against stored history,
                      // but sized directly off TargetWeight -- the Risk Engine's
                      // position/sector/correlation/drawdown limits are NOT
                      // applied during a backtest (see internal/backtest's own
                      // Assumptions list, shown in full on the strategy's Details
                      // page). A deployment goes through those gates and will
                      // come out smaller and slower than this. Surfaced here,
                      // not just on Details, since these are the numbers someone
                      // decides from before ever opening that page.
                      <p className="mt-1.5 text-[10px] text-muted-foreground">
                        Backtested without Risk Engine limits -- see Details for what's not modeled
                      </p>
                    )}
                    {!backtested && (
                      <p className="mt-4 border-t border-border pt-4 text-xs text-muted-foreground">
                        Not backtested yet
                      </p>
                    )}
                    <div className="mt-4 flex items-center justify-between text-xs text-muted-foreground">
                      <span>
                        Risk · <span className="capitalize text-foreground">{s.risk_level}</span>
                      </span>
                      <span>Min · {inr(Number(s.min_capital))}</span>
                    </div>
                    <div className="mt-5 flex gap-2">
                      <Button
                        variant="outline"
                        size="sm"
                        className="flex-1"
                        onClick={() => setDetailId(s.id)}
                      >
                        Details
                      </Button>
                      <Link to="/app/deploy/$id" params={{ id: s.id }} className="flex-1">
                        <Button
                          size="sm"
                          className="w-full gradient-primary text-primary-foreground"
                        >
                          Deploy <ArrowRight className="ml-1 h-3.5 w-3.5" />
                        </Button>
                      </Link>
                    </div>
                  </div>
                );
              })}
            </div>
          </Section>
        ))}
        {grouped.length === 0 && (
          <Section title="No matches">
            <div className="p-6 text-sm text-muted-foreground">Try clearing filters.</div>
          </Section>
        )}

        {beginnerStrategies.length > 0 && !beginnerOnly && !q && cat === "All" && (
          <Section
            title="New to trading? Start here"
            subtitle="Simple, explainable rules, a short holding period, and real backtested performance -- picked for a first deploy, not the fastest possible return."
          >
            <div className="grid gap-3 p-4 sm:grid-cols-2 lg:grid-cols-3">
              {beginnerStrategies.map((s) => (
                <div
                  key={s.id}
                  className="flex flex-col rounded-lg border border-primary/20 bg-primary/5 p-4"
                >
                  <div className="flex items-center gap-1.5 text-[10px] uppercase tracking-widest text-primary">
                    <GraduationCap className="h-3 w-3" /> Beginner friendly
                  </div>
                  <h4 className="mt-1.5 text-sm font-medium">{s.name}</h4>
                  <p className="mt-1 line-clamp-2 text-xs text-muted-foreground">{s.description}</p>
                  <div className="mt-3 flex gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      className="flex-1"
                      onClick={() => setDetailId(s.id)}
                    >
                      Details
                    </Button>
                    <Link to="/app/deploy/$id" params={{ id: s.id }} className="flex-1">
                      <Button size="sm" className="w-full gradient-primary text-primary-foreground">
                        Deploy
                      </Button>
                    </Link>
                  </div>
                </div>
              ))}
            </div>
          </Section>
        )}

        {mine && mine.length > 0 && (
          <Section title="My strategies" subtitle="Blends and custom strategies you've created">
            <ul className="divide-y divide-border">
              {mine.map((s) => (
                <li key={s.id} className="flex items-center justify-between gap-4 p-4">
                  <div className="min-w-0">
                    <p className="flex items-center gap-2 text-sm font-medium">
                      {s.name}
                      {!s.is_public && (
                        <span className="rounded-full bg-muted px-2 py-0.5 text-[10px] text-muted-foreground">
                          Private
                        </span>
                      )}
                    </p>
                    <p className="truncate text-xs text-muted-foreground">{s.description}</p>
                  </div>
                  <div className="flex shrink-0 gap-2">
                    <Button variant="outline" size="sm" onClick={() => setDetailId(s.id)}>
                      Details
                    </Button>
                    <Link to="/app/deploy/$id" params={{ id: s.id }}>
                      <Button size="sm" className="gradient-primary text-primary-foreground">
                        Deploy <ArrowRight className="ml-1 h-3.5 w-3.5" />
                      </Button>
                    </Link>
                  </div>
                </li>
              ))}
            </ul>
          </Section>
        )}
      </PageBody>

      <Dialog open={!!detailId} onOpenChange={(open) => !open && setDetailId(null)}>
        <DialogContent className="max-h-[85vh] max-w-4xl overflow-y-auto">
          {detailId && (
            <>
              {(() => {
                // Private blends (from "My strategies") never appear in
                // the public `strategies` list -- fall back to `mine` so
                // the dialog header still resolves for those.
                const s =
                  (strategies ?? []).find((x) => x.id === detailId) ??
                  (mine ?? []).find((x) => x.id === detailId);
                return (
                  <DialogHeader>
                    <DialogTitle>{s?.name ?? "Strategy details"}</DialogTitle>
                    {s && (
                      <DialogDescription>
                        {s.category} · {s.holding_period} · {s.risk_level} risk
                      </DialogDescription>
                    )}
                  </DialogHeader>
                );
              })()}
              <div className="flex justify-end gap-2 border-b border-border pb-4">
                <Link to="/app/deploy/$id" params={{ id: detailId }}>
                  <Button className="gradient-primary text-primary-foreground">
                    Deploy this strategy <ArrowRight className="ml-1 h-4 w-4" />
                  </Button>
                </Link>
              </div>
              <StrategyDetailBody strategyId={detailId} />
            </>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}
