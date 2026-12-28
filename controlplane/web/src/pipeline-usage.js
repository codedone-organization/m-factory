// A pipeline says what it is for: "job" (a job created by hand, API or an
// issue tracker) and "automation". A server that sends no usage allows both.
export function pipelinesFor(pipelines, usage) {
  return (pipelines || []).filter(pipeline => !Array.isArray(pipeline.usage) || pipeline.usage.includes(usage));
}
