/* Verify Go-created attachments using the independent HDF5 high-level API. */
#include <hdf5.h>
#include <hdf5_hl.h>
#include <stdio.h>
#include <string.h>

#define CHECK(test) do { if (!(test)) { fprintf(stderr, "%s\n", #test); return 1; } } while (0)

int main(int argc, char **argv) {
    CHECK(argc == 2);
    hid_t file = H5Fopen(argv[1], H5F_ACC_RDONLY, H5P_DEFAULT);
    hid_t x = H5Dopen2(file, "/x", H5P_DEFAULT);
    hid_t alt = H5Dopen2(file, "/alt", H5P_DEFAULT);
    hid_t grid = H5Dopen2(file, "/grid", H5P_DEFAULT);
    hid_t trace = H5Dopen2(file, "/run/trace", H5P_DEFAULT);
    char text[64];
    CHECK(H5DSis_scale(x) > 0 && H5DSis_scale(grid) == 0);
    CHECK(H5DSget_scale_name(x, text, sizeof text) == 4 && strcmp(text, "time") == 0);
    CHECK(H5DSget_label(grid, 0, text, sizeof text) == 5 && strcmp(text, "clock") == 0);
    CHECK(H5DSget_num_scales(grid, 0) == 2 && H5DSget_num_scales(grid, 1) == 0);
    CHECK(H5DSis_attached(grid, x, 0) > 0);
    CHECK(H5DSis_attached(grid, alt, 0) > 0);
    CHECK(H5DSis_attached(trace, x, 0) > 0);
    CHECK(H5Dclose(trace) >= 0 && H5Dclose(grid) >= 0);
    CHECK(H5Dclose(alt) >= 0 && H5Dclose(x) >= 0);
    CHECK(H5Fclose(file) >= 0);
    return 0;
}
