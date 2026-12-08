#include <stddef.h>
#include <stdint.h>
typedef struct scaler scaler;
scaler *scale_open(int w, int h, int sw, int sh);
int scale_h264(scaler *s);
void scale_rate(scaler *s, unsigned bps);
void scale_close(scaler *s);
int scale_decode(scaler *s, const uint8_t *data, size_t size);
/* Render the latest decoded desktop with the current cursor. */
int scale_frame(scaler *s, int x, int y,
                const uint8_t *rgba, const uint8_t *invert, int cw, int ch, int hx, int hy, const uint8_t **out,
                size_t *length);
