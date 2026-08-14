import { createFileRoute, useNavigate, Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { strategiesApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { inr } from "@/lib/format";
import { toast } from "sonner";
import { ArrowRight, Check } from "lucide-react";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/_authenticated/app/marketplace/combine")({
  component: CombineStrategies,
});

const MAX_COMPONENTS = 3;

function CombineStrategies() {
  const navigate = useNavigate();
  const { data: strategies } = useQuery({
    queryKey: ["marketplace"],
    queryFn: async () =>
      (await strategiesApi.listPublic()).sort((a, b) => a.name.localeCompare(b.name)),
  });

  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  // Raw text per strategy, not a number: a controlled <input> bound directly
  // to a number snaps back to "0" the instant the field is cleared
  // (Number("") === 0), so the box can never sit empty while the user is
  // mid-edit.
  const [weightsText, setWeightsText] = useState<Record<string, string>>({});
  const weightFor = (id: string) => Number(weightsText[id]) || 0;
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [isPublic, setIsPublic] = useState(false);
  const [creating, setCreating] = useState(false);

  const selected = useMemo(
    () => (strategies ?? []).filter((s) => selectedIds.includes(s.id)),
    [strategies, selectedIds],
  );

  const weightSum = selected.reduce((sum, s) => sum + weightFor(s.id), 0);

  function toggle(id: string) {
    setSelectedIds((prev) => {
      if (prev.includes(id)) {
        const next = prev.filter((x) => x !== id);
        return next;
      }
      if (prev.length >= MAX_COMPONENTS) {
        toast.error(`A blend can combine at most ${MAX_COMPONENTS} strategies`);
        return prev;
      }
      const next = [...prev, id];
      // Default to an even split across whatever's selected so far --
      // the backend normalizes regardless, this is just a sane starting
      // point rather than 0.
      setWeightsText((w) => {
        const evenShare = Math.round(100 / next.length);
        const updated = { ...w };
        for (const sid of next) updated[sid] = String(evenShare);
        return updated;
      });
      return next;
    });
  }

  async function create() {
    if (selected.length < 2) {
      toast.error("Pick at least 2 strategies to combine");
      return;
    }
    if (!name.trim()) {
      toast.error("Give this blend a name");
      return;
    }
    if (weightSum <= 0) {
      toast.error("Weights can't all be zero");
      return;
    }
    setCreating(true);
    try {
      const blend = await strategiesApi.createBlend({
        name: name.trim(),
        description: description.trim() || undefined,
        strategy_ids: selected.map((s) => s.id),
        weights: selected.map((s) => weightFor(s.id)),
        is_public: isPublic,
      });
      toast.success(`${blend.name} created`);
      navigate({ to: "/app/deploy/$id", params: { id: blend.id } });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to create blend");
    } finally {
      setCreating(false);
    }
  }

  return (
    <>
      <PageHeader
        title="Combine strategies"
        subtitle="Pick 2-3 strategies and blend their signals into one deployable strategy."
        actions={
          <Link to="/app/marketplace">
            <Button variant="outline" size="sm">
              Back
            </Button>
          </Link>
        }
      />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="space-y-4 lg:col-span-2">
            <Section
              title="Pick components"
              subtitle={`${selectedIds.length}/${MAX_COMPONENTS} selected -- only public marketplace strategies can be combined`}
            >
              <ul className="max-h-[28rem] divide-y divide-border overflow-y-auto">
                {(strategies ?? []).map((s) => {
                  const isSelected = selectedIds.includes(s.id);
                  return (
                    <li key={s.id}>
                      <button
                        onClick={() => toggle(s.id)}
                        className={cn(
                          "flex w-full items-center justify-between gap-4 px-4 py-3 text-left text-sm hover:bg-surface-2",
                          isSelected && "bg-primary/5",
                        )}
                      >
                        <div className="min-w-0">
                          <p className="font-medium">{s.name}</p>
                          <p className="truncate text-xs text-muted-foreground">
                            {s.category} · {s.risk_level} risk · min {inr(Number(s.min_capital))}
                          </p>
                        </div>
                        <div
                          className={cn(
                            "grid h-5 w-5 shrink-0 place-items-center rounded border",
                            isSelected ? "border-primary bg-primary text-primary-foreground" : "border-border",
                          )}
                        >
                          {isSelected && <Check className="h-3.5 w-3.5" />}
                        </div>
                      </button>
                    </li>
                  );
                })}
              </ul>
            </Section>

            {selected.length > 0 && (
              <Section title="Weights" subtitle="How much of the blend each strategy controls">
                <div className="space-y-3 p-4">
                  {selected.map((s) => (
                    <div key={s.id} className="flex items-center gap-3">
                      <span className="min-w-0 flex-1 truncate text-sm">{s.name}</span>
                      <Input
                        type="number"
                        min={0}
                        max={100}
                        value={weightsText[s.id] ?? ""}
                        onChange={(e) =>
                          setWeightsText((w) => ({ ...w, [s.id]: e.target.value }))
                        }
                        className="w-24"
                      />
                      <span className="w-6 text-xs text-muted-foreground">%</span>
                    </div>
                  ))}
                  <p
                    className={cn(
                      "text-xs",
                      Math.round(weightSum) === 100 ? "text-muted-foreground" : "text-warning",
                    )}
                  >
                    Total: {weightSum.toFixed(0)}%
                    {Math.round(weightSum) !== 100 &&
                      " -- doesn't need to be exactly 100, it'll be normalized automatically"}
                  </p>
                </div>
              </Section>
            )}
          </div>

          <div className="space-y-4">
            <Section title="Details">
              <div className="space-y-4 p-4">
                <div>
                  <Label>Name</Label>
                  <Input
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="e.g. Momentum + Trend Guard"
                    className="mt-1.5"
                  />
                </div>
                <div>
                  <Label>Description (optional)</Label>
                  <Input
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="Auto-generated from your components if left blank"
                    className="mt-1.5"
                  />
                </div>
                <label className="flex items-start gap-2 text-sm">
                  <input
                    type="checkbox"
                    checked={isPublic}
                    onChange={(e) => setIsPublic(e.target.checked)}
                    className="mt-0.5"
                  />
                  Share to the marketplace (otherwise it's private to you)
                </label>
              </div>
            </Section>

            {selected.length > 0 && (
              <div className="rounded-xl border border-border bg-card p-5 text-sm">
                <p className="text-xs uppercase tracking-widest text-muted-foreground">Preview</p>
                <ul className="mt-3 space-y-1.5">
                  {selected.map((s) => (
                    <li key={s.id} className="flex justify-between">
                      <span className="truncate">{s.name}</span>
                      <span className="num text-muted-foreground">
                        {weightSum > 0 ? ((weightFor(s.id) / weightSum) * 100).toFixed(0) : 0}%
                      </span>
                    </li>
                  ))}
                </ul>
                <div className="mt-3 border-t border-border pt-3 text-xs text-muted-foreground">
                  Min capital: {inr(Math.max(...selected.map((s) => Number(s.min_capital))))}
                </div>
              </div>
            )}

            <Button
              onClick={create}
              disabled={creating || selected.length < 2 || !name.trim()}
              className="w-full gradient-primary text-primary-foreground"
            >
              {creating ? "Creating…" : "Create blend"}
              <ArrowRight className="ml-1 h-4 w-4" />
            </Button>
          </div>
        </div>
      </PageBody>
    </>
  );
}
