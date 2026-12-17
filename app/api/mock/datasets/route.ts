import { isDatasetCompatible } from "@/lib/config";
import { mockDatasets } from "@/lib/mock/data";
import { mockDelay } from "@/lib/mock/delay";
import { withMockLocal } from "@/lib/mock/downloads";
import type { FilterMode, QueryType } from "@/lib/types";

const QUERY_TYPES: QueryType[] = ["dense", "sparse", "hybrid"];
const FILTER_MODES: FilterMode[] = ["filtered", "unfiltered"];

export async function GET(request: Request) {
  await mockDelay(500);
  const url = new URL(request.url);
  const queryType = url.searchParams.get("queryType") as QueryType;
  const filtering = url.searchParams.get("filtering") as FilterMode;
  if (!QUERY_TYPES.includes(queryType) || !FILTER_MODES.includes(filtering)) {
    return Response.json({ message: "queryType and filtering query parameters are required." }, { status: 400 });
  }
  return Response.json({
    datasets: mockDatasets.filter((d) => isDatasetCompatible(d, queryType, filtering)).map(withMockLocal),
  });
}
