import { KnowledgeEvaluations } from "@/components/knowledge/knowledge-evaluations";

export default async function KnowledgeEvaluationsPage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = await params;
  return <KnowledgeEvaluations id={id} />;
}
