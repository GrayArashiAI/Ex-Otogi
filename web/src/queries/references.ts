import { queryOptions } from "@tanstack/react-query";
import { api, data, type Schemas } from "@/api/client";

export type Reference = Schemas["Reference"];

export const referencesQuery = queryOptions({
  queryKey: ["modules", "media", "references"],
  queryFn: () => data(api.GET("/api/modules/media/references")),
});

/** referenceURL is where a reference picture is served. It never changes for
 * a number, so the browser keeps it. */
export const referenceURL = (id: number) => `/api/modules/media/references/${id}/picture`;

/** uploadReference keeps a picture as a reference picture, its description
 * empty. A refusal is an ApiError whose message says why. */
export const uploadReference = (file: Blob) =>
  data(
    api.POST("/api/modules/media/references", {
      // The body is the picture's bytes, sent as they are.
      body: file as unknown as string,
      bodySerializer: (body) => body,
      headers: { "Content-Type": "application/octet-stream" },
    }),
  );

export const describeReference = (id: number, description: string) =>
  data(api.PATCH("/api/modules/media/references/{id}", { params: { path: { id } }, body: { description } }));

export const removeReference = (id: number) =>
  data(api.DELETE("/api/modules/media/references/{id}", { params: { path: { id } } }));
