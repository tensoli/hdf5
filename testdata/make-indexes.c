/* Independent sparse chunk indexes with v4 layout messages. */
#include <hdf5.h>
#include <stdio.h>

#define CHECK(test) do { if (!(test)) { fprintf(stderr, "%s\n", #test); return 1; } } while (0)

int main(int argc, char **argv) {
    CHECK(argc == 2);
    hid_t access = H5Pcreate(H5P_FILE_ACCESS);
    CHECK(H5Pset_libver_bounds(access, H5F_LIBVER_V110, H5F_LIBVER_V110) >= 0);
    hid_t f = H5Fcreate(argv[1], H5F_ACC_TRUNC, H5P_DEFAULT, access);
    hid_t mem = H5Screate(H5S_SCALAR);
    const hsize_t points[] = {0, 3, 4, 19, 20, 243, 244, 1023, 1024, 4096, 65500, 70000, 1050000};
    const char *names[] = {"fixed", "grow", "tree", "fixed_z", "grow_z", "tree_z"};
    for (int k = 0; k < 6; k++) {
        hsize_t shape[] = {1050001, 1}, max[] = {1050001, 1}, chunks[] = {1, 1};
        if (k % 3 > 0) max[0] = H5S_UNLIMITED;
        if (k % 3 == 2) max[1] = H5S_UNLIMITED;
        hid_t space = H5Screate_simple(2, shape, max);
        hid_t props = H5Pcreate(H5P_DATASET_CREATE);
        CHECK(H5Pset_chunk(props, 2, chunks) >= 0);
        if (k >= 3) CHECK(H5Pset_deflate(props, 2) >= 0);
        hid_t ds = H5Dcreate2(f, names[k], H5T_STD_U8LE, space, H5P_DEFAULT, props, H5P_DEFAULT);
        for (unsigned i = 0; i < sizeof(points)/sizeof(points[0]); i++) {
            unsigned char val = i + 1;
            hsize_t coord[] = {points[i], 0};
            CHECK(H5Sselect_elements(space, H5S_SELECT_SET, 1, coord) >= 0);
            CHECK(H5Dwrite(ds, H5T_NATIVE_UCHAR, mem, space, H5P_DEFAULT, &val) >= 0);
        }
        CHECK(H5Dclose(ds) >= 0 && H5Pclose(props) >= 0 && H5Sclose(space) >= 0);
    }
    CHECK(H5Sclose(mem) >= 0 && H5Pclose(access) >= 0 && H5Fclose(f) >= 0);
    return 0;
}
