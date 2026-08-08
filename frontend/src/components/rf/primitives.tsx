import { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { Skeleton } from "@/components/ui/skeleton";

export function PageHeader({
  title,
  subtitle,
  actions,
}: {
  title: string;
  subtitle?: string;
  actions?: ReactNode;
}) {
  return (
    <div className="flex flex-col gap-4 border-b border-border px-6 py-6 md:flex-row md:items-center md:justify-between md:px-10 md:py-8">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight md:text-3xl">{title}</h1>
        {subtitle && <p className="mt-1 text-sm text-muted-foreground">{subtitle}</p>}
      </div>
      {actions && <div className="flex flex-wrap gap-2">{actions}</div>}
    </div>
  );
}

export function StatCard({
  label,
  value,
  delta,
  deltaTone = "success",
  hint,
  loading = false,
}: {
  label: string;
  value: ReactNode;
  delta?: string;
  deltaTone?: "success" | "destructive" | "muted";
  hint?: string;
  /** Shows a skeleton in place of value/delta/hint while the backing query is in flight,
   *  instead of silently rendering as if there were no data. */
  loading?: boolean;
}) {
  return (
    <div className="rounded-xl border border-border bg-card p-5">
      <p className="text-xs uppercase tracking-widest text-muted-foreground">{label}</p>
      {loading ? (
        <>
          <Skeleton className="mt-2 h-8 w-24" />
          <Skeleton className="mt-2 h-3 w-32" />
        </>
      ) : (
        <>
          {/* Keying on the formatted value remounts this span whenever it
              changes, which restarts the value-flash CSS animation --
              cheaper and more reliable than tracking "did it change" in
              JS state. */}
          <p key={String(value)} className="value-flash num -mx-1 mt-2 px-1 text-2xl font-semibold">
            {value}
          </p>
          {delta && (
            <p
              className={cn(
                "num mt-1 text-xs",
                deltaTone === "success" && "text-success",
                deltaTone === "destructive" && "text-destructive",
                deltaTone === "muted" && "text-muted-foreground",
              )}
            >
              {delta}
            </p>
          )}
          {hint && <p className="mt-1 text-xs text-muted-foreground">{hint}</p>}
        </>
      )}
    </div>
  );
}

export function Section({
  title,
  subtitle,
  children,
  actions,
  className,
}: {
  title: string;
  subtitle?: string;
  children: ReactNode;
  actions?: ReactNode;
  className?: string;
}) {
  return (
    <section className={cn("rounded-xl border border-border bg-card", className)}>
      <div className="flex items-center justify-between border-b border-border px-5 py-4">
        <div>
          <h2 className="text-sm font-medium">{title}</h2>
          {subtitle && <p className="text-xs text-muted-foreground">{subtitle}</p>}
        </div>
        {actions}
      </div>
      <div>{children}</div>
    </section>
  );
}

export function PageBody({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cn("px-6 py-6 md:px-10 md:py-8 space-y-6", className)}>{children}</div>;
}

export function Empty({ title, body, cta }: { title: string; body?: string; cta?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center gap-3 p-12 text-center">
      <p className="text-sm font-medium">{title}</p>
      {body && <p className="max-w-md text-xs text-muted-foreground">{body}</p>}
      {cta}
    </div>
  );
}
