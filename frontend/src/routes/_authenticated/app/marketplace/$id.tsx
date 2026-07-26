import { createFileRoute, Link } from "@tanstack/react-router";
import { strategiesApi } from "@/lib/api/resources";
import { useQuery } from "@tanstack/react-query";
import { PageBody, PageHeader } from "@/components/rf/primitives";
import { StrategyDetailBody } from "@/components/rf/strategy-detail";
import { Button } from "@/components/ui/button";
import { ArrowRight } from "lucide-react";

export const Route = createFileRoute("/_authenticated/app/marketplace/$id")({
  component: Detail,
});

function Detail() {
  const { id } = Route.useParams();
  const { data: strategy } = useQuery({
    queryKey: ["strategy", id],
    queryFn: () => strategiesApi.getById(id),
  });

  return (
    <>
      <PageHeader
        title={strategy?.name ?? "Strategy"}
        subtitle={
          strategy ? `${strategy.category} · ${strategy.holding_period} · ${strategy.risk_level} risk` : ""
        }
        actions={
          <>
            <Link to="/app/marketplace">
              <Button variant="outline" size="sm">
                Back
              </Button>
            </Link>
            <Link to="/app/deploy/$id" params={{ id }}>
              <Button size="sm" className="gradient-primary text-primary-foreground">
                Deploy this strategy <ArrowRight className="ml-1 h-4 w-4" />
              </Button>
            </Link>
          </>
        }
      />
      <PageBody>
        <StrategyDetailBody strategyId={id} />
      </PageBody>
    </>
  );
}
